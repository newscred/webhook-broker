package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/newscred/webhook-broker/storage/data"
)

// MessageDBRepository is the MessageRepository implementation
type MessageDBRepository struct {
	db                 *sql.DB
	channelRepository  ChannelRepository
	producerRepository ProducerRepository
}

var (
	// ErrDuplicateMessageIDForChannel represents when the a message with same ID already exists
	ErrDuplicateMessageIDForChannel = errors.New("duplicate message id for channel")
	// ErrNoTxInContext represents the case where transaction is not passed in the context
	ErrNoTxInContext = errors.New("no tx value in content")
	// ErrInvalidPruneLimit is returned when GetPrunableMessages is called with a non-positive limit
	ErrInvalidPruneLimit = errors.New("prune limit must be positive")
	mysqlErrorMap        = map[uint16]error{
		// https://dev.mysql.com/doc/mysql-errors/8.0/en/server-error-reference.html#error_er_dup_entry
		1062: ErrDuplicateMessageIDForChannel,
	}
)

// ContextKey represents context key
type ContextKey string

const (
	messageSelectRowCommonQuery            = "SELECT id, messageId, producerId, channelId, payload, contentType, priority, status, receivedAt, outboxedAt, headers, createdAt, updatedAt FROM message WHERE"
	txContextKey                ContextKey = "tx"
	// NO_SEMIJOIN keeps MySQL from running each NOT EXISTS as an antijoin that full-scans and materializes
	// `job` / `job_parking`; with it, each candidate is probed through jobs_by_message and the job_parking
	// UNIQUE (messageId, consumerId) index, so the cost depends on the page, not the table size. sqlite
	// treats the hints as comments.
	pruneMessageQuery string = `SELECT
		m.id, m.messageId, m.producerId, m.channelId, m.payload, m.contentType, m.priority, m.status, m.receivedAt, m.outboxedAt, m.headers, m.createdAt, m.updatedAt
		FROM message m
		WHERE m.status = ? AND m.createdAt <= ? AND NOT EXISTS (
			SELECT /*+ NO_SEMIJOIN() */ 1
			FROM job j
			WHERE j.messageId = m.id AND j.status <> ?
			LIMIT 1
		) AND NOT EXISTS (
			SELECT /*+ NO_SEMIJOIN() */ 1
			FROM job_parking p
			WHERE p.messageId = m.id
		)`
)

// Create creates a new message if message.MessageID does not already exist; please ensure QuickFix is called before repo is called
func (msgRepo *MessageDBRepository) Create(message *data.Message) (err error) {
	if !message.IsInValidState() {
		err = data.ErrInsufficientInformationForCreating
	}
	if err == nil {
		_, msgErr := msgRepo.Get(message.GetChannelIDSafely(), message.MessageID)
		if msgErr == nil {
			err = ErrDuplicateMessageIDForChannel
		} else {
			err = transactionalSingleRowWriteExec(msgRepo.db, emptyOps, "INSERT INTO message (id, channelId, producerId, messageId, payload, contentType, priority, status, receivedAt, outboxedAt, headers, createdAt, updatedAt) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
				args2SliceFnWrapper(message.ID, message.BroadcastedTo.ChannelID, message.ProducedBy.ProducerID, message.MessageID, message.Payload, message.ContentType, message.Priority, message.Status, message.ReceivedAt, message.OutboxedAt, message.Headers, message.CreatedAt, message.UpdatedAt))
			err = normalizeDBError(err, mysqlErrorMap)
		}
	}
	return err
}

// Get retrieves a message for a channel if it exists
func (msgRepo *MessageDBRepository) Get(channelID string, messageID string) (*data.Message, error) {
	channel, err := msgRepo.channelRepository.Get(channelID)
	if err != nil {
		return &data.Message{}, err
	}
	message, err := msgRepo.getSingleMessage(messageSelectRowCommonQuery+" channelId like ? and messageId like ?", args2SliceFnWrapper(channelID, messageID), false)
	if err == nil {
		message.BroadcastedTo = channel
	}
	return message, err
}

func (msgRepo *MessageDBRepository) getSingleMessage(query string, queryArgs func() []interface{}, loadChannel bool) (message *data.Message, err error) {
	var producerID string
	var channelID string
	message = &data.Message{}
	if err == nil {
		err = querySingleRow(msgRepo.db, query, queryArgs,
			args2SliceFnWrapper(&message.ID, &message.MessageID, &producerID, &channelID, &message.Payload, &message.ContentType, &message.Priority, &message.Status, &message.ReceivedAt, &message.OutboxedAt, &message.Headers, &message.CreatedAt, &message.UpdatedAt))
	}
	if err == nil {
		message.ProducedBy, err = msgRepo.producerRepository.Get(producerID)
	}
	if loadChannel && err == nil {
		message.BroadcastedTo, err = msgRepo.channelRepository.Get(channelID)
	}
	return message, err
}

// GetByID retrieves a message by its ID
func (msgRepo *MessageDBRepository) GetByID(id string) (*data.Message, error) {
	return msgRepo.getSingleMessage(messageSelectRowCommonQuery+" id like ?", args2SliceFnWrapper(id), true)
}

// GetByIDs retrieves messages by their IDs
func (msgRepo *MessageDBRepository) GetByIDs(ids []string) ([]*data.Message, error) {
	if len(ids) == 0 {
		return []*data.Message{}, nil
	}
	messages := make([]*data.Message, 0, len(ids))
	queryArgs := make([]interface{}, len(ids))
	clauseArgs := make([]string, len(ids))
	for i, id := range ids {
		queryArgs[i] = id
		clauseArgs[i] = "?"
	}
	scanArgs := func() []interface{} {
		msg := &data.Message{}
		msg.ProducedBy = &data.Producer{}
		msg.BroadcastedTo = &data.Channel{}
		messages = append(messages, msg)
		return []interface{}{&msg.ID, &msg.MessageID, &msg.ProducedBy.ProducerID, &msg.BroadcastedTo.ChannelID, &msg.Payload, &msg.ContentType, &msg.Priority, &msg.Status, &msg.ReceivedAt, &msg.OutboxedAt, &msg.Headers, &msg.CreatedAt, &msg.UpdatedAt}
	}
	baseQuery := messageSelectRowCommonQuery + " id IN (" + strings.Join(clauseArgs, ", ") + ")"
	err := queryRows(msgRepo.db, baseQuery, args2SliceFnWrapper(queryArgs...), scanArgs)
	if err != nil {
		log.Error().Err(err).Msg("error - could not get message list from IDs")
	}
	// TODO: set `ProducedBy` & `BroadcastedTo` using cached Producer & Channel
	return messages, err
}

// SetDispatched sets the status of the message to dispatched within the transaction passed via txContext
func (msgRepo *MessageDBRepository) SetDispatched(txContext context.Context, message *data.Message) error {
	if message == nil || !message.IsInValidState() {
		return ErrInvalidStateToSave
	}
	tx, ok := txContext.Value(txContextKey).(*sql.Tx)
	if ok {
		currentTime := time.Now()
		err := inTransactionExec(tx, emptyOps, "UPDATE message SET status = ?, outboxedAt = ?, updatedAt = ? WHERE id like ? and status = ?", args2SliceFnWrapper(data.MsgStatusDispatched, currentTime, currentTime, message.ID, data.MsgStatusAcknowledged), int64(1))
		if err == nil {
			message.Status = data.MsgStatusDispatched
			message.OutboxedAt = currentTime
			message.UpdatedAt = currentTime
		}
		return err
	}
	return ErrNoTxInContext
}

func (msgRepo *MessageDBRepository) getMessages(baseQuery string, args ...interface{}) ([]*data.Message, *data.Pagination, error) {
	return msgRepo.getMessagesWithContext(context.Background(), baseQuery, args...)
}

func (msgRepo *MessageDBRepository) getMessagesWithContext(ctx context.Context, baseQuery string, args ...interface{}) ([]*data.Message, *data.Pagination, error) {
	pageMessages := make([]*data.Message, 0, 100)
	newPage := &data.Pagination{}
	scanArgs := func() []interface{} {
		msg := &data.Message{}
		msg.ProducedBy = &data.Producer{}
		msg.BroadcastedTo = &data.Channel{}
		pageMessages = append(pageMessages, msg)
		return []interface{}{&msg.ID, &msg.MessageID, &msg.ProducedBy.ProducerID, &msg.BroadcastedTo.ChannelID, &msg.Payload, &msg.ContentType, &msg.Priority, &msg.Status, &msg.ReceivedAt, &msg.OutboxedAt, &msg.Headers, &msg.CreatedAt, &msg.UpdatedAt}
	}
	err := queryRowsWithContext(ctx, msgRepo.db, baseQuery, args2SliceFnWrapper(args...), scanArgs)
	if err == nil {
		for _, msg := range pageMessages {
			msg.BroadcastedTo, _ = msgRepo.channelRepository.Get(msg.BroadcastedTo.ChannelID)
			msg.ProducedBy, _ = msgRepo.producerRepository.Get(msg.ProducedBy.ProducerID)
		}
		msgCount := len(pageMessages)
		if msgCount > 0 {
			newPage = data.NewPagination(pageMessages[msgCount-1], pageMessages[0])
		}
	} else {
		log.Error().Err(err).Msg("error - could get list messages needing to be dispatched")
	}
	return pageMessages, newPage, err
}

// GetMessagesNotDispatchedForCertainPeriod retrieves messages in acknowledged state despite `delta` being passed.
func (msgRepo *MessageDBRepository) GetMessagesNotDispatchedForCertainPeriod(delta time.Duration) []*data.Message {
	messages := make([]*data.Message, 0, 100)
	if delta > 0 {
		delta = -1 * delta
	}
	earliestReceivedAt := time.Now().Add(delta)
	page := data.NewPagination(nil, nil)
	more := true
	for more {
		baseQuery := messageSelectRowCommonQuery + " status = ? AND receivedAt <= ?" + getPaginationQueryFragmentWithConfigurablePageSize(page, true, largePageSizeWithOrder)
		pageMessages, pagination, err := msgRepo.getMessages(baseQuery, appendWithPaginationArgs(page, data.MsgStatusAcknowledged, earliestReceivedAt)...)
		if err == nil {
			msgCount := len(pageMessages)
			if msgCount <= 0 {
				more = false
			} else {
				messages = append(messages, pageMessages...)
				page.Next = pagination.Next
			}
		} else {
			log.Error().Err(err).Msg("error - could get list messages needing to be dispatched")
			more = false
		}
	}
	return messages
}

// GetMessagesForChannel retrieves messages broadcasted to a specific channel
func (msgRepo *MessageDBRepository) GetMessagesForChannel(channelID string, page *data.Pagination, statusFilters ...data.MsgStatus) ([]*data.Message, *data.Pagination, error) {
	nilMessages := make([]*data.Message, 0)
	defaultEmptyPagination := &data.Pagination{}
	statusFilterStrings := func(statusFilters []data.MsgStatus) []string {
		result := make([]string, len(statusFilters))
		for i, status := range statusFilters {
			result[i] = strconv.Itoa(int(status))
		}
		return result
	}
	if page == nil || (page.Next != nil && page.Previous != nil) {
		return nilMessages, defaultEmptyPagination, ErrPaginationDeadlock
	}
	_, err := msgRepo.channelRepository.Get(channelID)
	if err != nil {
		return nilMessages, defaultEmptyPagination, err
	}
	statusFilterQueryString := ""
	if len(statusFilters) > 0 {
		statusFilterQueryString = " AND status IN (" + strings.Join(statusFilterStrings(statusFilters), ",") + ")"
	}

	baseQuery := messageSelectRowCommonQuery + " channelId like ?" + statusFilterQueryString + getPaginationQueryFragmentWithConfigurablePageSize(page, true, pageSizeWithOrder)
	return msgRepo.getMessages(baseQuery, appendWithPaginationArgs(page, channelID)...)
}

// GetPrunableMessages returns up to limit messages created at or before cutoff whose jobs are all delivered,
// newest first. When after is non-nil only messages strictly older than that cursor (by createdAt, then id)
// are returned, so a caller can walk the whole eligible range exactly once by passing back the returned
// cursor. The returned cursor is nil when no messages are returned. The query honours ctx cancellation.
func (msgRepo *MessageDBRepository) GetPrunableMessages(ctx context.Context, cutoff time.Time, after *data.Cursor, limit int) ([]*data.Message, *data.Cursor, error) {
	if limit <= 0 {
		return nil, nil, ErrInvalidPruneLimit
	}
	query := pruneMessageQuery
	args := []interface{}{data.MsgStatusDispatched, cutoff, data.JobDelivered}
	if after != nil {
		// Full (createdAt, id) keyset so rows sharing a createdAt with the cursor are neither skipped nor repeated.
		query += " AND (m.createdAt < ? OR (m.createdAt = ? AND m.id < ?))"
		args = append(args, after.Timestamp, after.Timestamp, after.ID)
	}
	query += " " + fmt.Sprintf(string(baseOrderByWithPrefixFmtClause), "m", "m", fmt.Sprintf("LIMIT %d", limit))
	messages, _, err := msgRepo.getMessagesWithContext(ctx, query, args...)
	if err != nil {
		return nil, nil, err
	}
	if len(messages) == 0 {
		return messages, nil, nil
	}
	cursor, err := messages[len(messages)-1].GetCursor()
	return messages, cursor, err
}

func (msgRepo *MessageDBRepository) DeleteMessage(message *data.Message) error {
	err := transactionalWrites(msgRepo.db, func(tx *sql.Tx) error {
		return inTransactionExec(tx, emptyOps, "DELETE FROM message WHERE id like ?", args2SliceFnWrapper(message.ID), 0)
	})
	return err
}

func (msgRepo *MessageDBRepository) GetMessageStatusCountsByChannel(channelID string) ([]*data.StatusCount[data.MsgStatus], error) {
	result := make([]*data.StatusCount[data.MsgStatus], 0)
	query := "SELECT status, count(id), min(receivedAt) as oldestItemTimestamp, max(receivedAt) as newestItemTimestamp FROM message WHERE channelId like ? GROUP BY status"
	scanStatusCount := func() []interface{} {
		statusCount := &data.StatusCount[data.MsgStatus]{}
		result = append(result, statusCount)
		return []interface{}{&statusCount.Status, &statusCount.Count, &statusCount.OldestItemTimestamp, &statusCount.NewestItemTimestamp}
	}
	err := queryRows(msgRepo.db, query, args2SliceFnWrapper(channelID), scanStatusCount)
	return result, err
}

func (msgRepo *MessageDBRepository) DeleteMessagesAndJobs(ctx context.Context, messageIDs []string) error {
	if len(messageIDs) == 0 {
		return nil // Nothing to delete
	}

	batchSize := 100
	err := transactionalWrites(msgRepo.db, func(tx *sql.Tx) error {
		for i := 0; i < len(messageIDs); i += batchSize {
			end := min(i+batchSize, len(messageIDs))
			batch := messageIDs[i:end]

			// Delete jobs first
			queryJobs := fmt.Sprintf("DELETE FROM job WHERE messageId IN (%s)", placeholders(len(batch)))
			argsJobs := make([]interface{}, len(batch))
			for j, id := range batch {
				argsJobs[j] = id
			}
			_, err := tx.ExecContext(ctx, queryJobs, argsJobs...)
			if err != nil {
				return fmt.Errorf("failed to delete jobs: %w", err)
			}

			// Delete messages
			queryMessages := fmt.Sprintf("DELETE FROM message WHERE id IN (%s)", placeholders(len(batch)))
			argsMessages := make([]interface{}, len(batch))
			for j, id := range batch {
				argsMessages[j] = id
			}
			_, err = tx.ExecContext(ctx, queryMessages, argsMessages...)
			if err != nil {
				return fmt.Errorf("failed to delete messages: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to delete batch of messages and jobs: %w", err)
	}
	return nil
}

func placeholders(n int) string {
	return strings.Repeat("?,", n-1) + "?"
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// NewMessageRepository creates a new instance of MessageRepository
func NewMessageRepository(db *sql.DB, channelRepo ChannelRepository, producerRepo ProducerRepository) MessageRepository {
	panicIfNoDBConnectionPool(db)
	return &MessageDBRepository{db: db, channelRepository: channelRepo, producerRepository: producerRepo}
}
