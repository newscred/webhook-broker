package storage

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/newscred/webhook-broker/storage/data"
)

const (
	jobPropertyCount     = 11
	jobCommonProjection  = "SELECT id, messageId, consumerId, status, dispatchReceivedAt, retryAttemptCount, statusChangedAt, earliestNextAttemptAt, createdAt, updatedAt, priority, incrementalTimeout"
	jobCommonSelectQuery = jobCommonProjection + " FROM job WHERE"
)

// DeliveryJobDBRepository is the DeliveryJobRepository's RDBMS implementation
type DeliveryJobDBRepository struct {
	db                 *sql.DB
	mesageRepository   MessageRepository
	consumerRepository ConsumerRepository
}

// DispatchMessage saves the delivery jobs and updates the message status in one atomic state
func (djRepo *DeliveryJobDBRepository) DispatchMessage(message *data.Message, deliveryJobs ...*data.DeliveryJob) (err error) {
	return djRepo.DispatchMessageWithParking(message, deliveryJobs, nil)
}

// DispatchMessageWithParking saves the delivery jobs into job, the parked jobs (of effectively paused consumers)
// into job_parking and updates the message status, all in one transaction
func (djRepo *DeliveryJobDBRepository) DispatchMessageWithParking(message *data.Message, deliveryJobs []*data.DeliveryJob, parkedJobs []*data.DeliveryJob) (err error) {
	if message == nil || !message.IsInValidState() {
		err = ErrInvalidStateToSave
	}
	args := make([]interface{}, 0, len(deliveryJobs)*jobPropertyCount)
	query := "INSERT INTO job (id, messageId, consumerId, dispatchReceivedAt, statusChangedAt, earliestNextAttemptAt, status, createdAt, updatedAt, priority, incrementalTimeout) VALUES"
	if err == nil {
		for _, job := range deliveryJobs {
			if job == nil || !job.IsInValidState() || job.Message.ID != message.ID {
				err = ErrInvalidStateToSave
				break
			}
			args = append(args, job.ID, job.Message.ID, job.Listener.ID, job.DispatchReceivedAt, job.StatusChangedAt, job.EarliestNextAttemptAt, job.Status, job.CreatedAt, job.UpdatedAt, job.Priority, job.IncrementalTimeout)
			query = query + " (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?),"
		}
	}
	if err == nil {
		for _, job := range parkedJobs {
			if job == nil || !job.IsInValidState() || job.Message.ID != message.ID {
				err = ErrInvalidStateToSave
				break
			}
		}
	}
	if err == nil {
		query = query[:len(query)-1]
		txs := make([]func(tx *sql.Tx) error, 0, 3)
		if len(deliveryJobs) > 0 {
			txs = append(txs, func(tx *sql.Tx) error {
				return inTransactionExec(tx, emptyOps, query, args2SliceFnWrapper(args...), int64(len(deliveryJobs)))
			})
		}
		if len(parkedJobs) > 0 {
			txs = append(txs, func(tx *sql.Tx) error {
				return insertParkedJobsInTx(tx, parkedJobs, time.Now())
			})
		}
		txs = append(txs, func(tx *sql.Tx) error {
			return djRepo.mesageRepository.SetDispatched(context.WithValue(context.Background(), txContextKey, tx), message)
		})
		err = transactionalWrites(djRepo.db, txs...)
	}
	if err == nil {
		for _, job := range parkedJobs {
			job.Status = data.JobParked
		}
	}
	return err
}

const (
	updateJobStatusQuery = "UPDATE job SET status = ?, incrementalTimeout = ?, statusChangedAt = ?, updatedAt = ? WHERE id like ? and status = ?"
)

var (
	// jobNotPausedClause is appended to hand-out transitions so a job is never handed to an effectively paused consumer,
	// regardless of how stale a node's in-memory pause snapshot is
	jobNotPausedClause = " AND " + fmt.Sprintf(notEffectivelyPausedFmt, "job.consumerId")
)

func (djRepo *DeliveryJobDBRepository) updateJobStatus(deliveryJob *data.DeliveryJob, from data.JobStatus, to data.JobStatus) (err error) {
	return djRepo.updateJobStatusWithQuery(deliveryJob, from, to, updateJobStatusQuery)
}

func (djRepo *DeliveryJobDBRepository) updateJobStatusWithQuery(deliveryJob *data.DeliveryJob, from data.JobStatus, to data.JobStatus, query string) (err error) {
	currentTime := time.Now()
	err = transactionalSingleRowWriteExec(djRepo.db, emptyOps, query, args2SliceFnWrapper(to, deliveryJob.IncrementalTimeout, currentTime, currentTime, deliveryJob.ID, from))
	if err == nil {
		deliveryJob.Status = to
		deliveryJob.StatusChangedAt = currentTime
		deliveryJob.UpdatedAt = currentTime
	}
	return err
}

// MarkJobInflight sets the status of the job to Inflight if the job is Queued in the DB, its retry attempt count still
// matches the object's, and its consumer is not effectively paused; else returns error (ErrNoRowsUpdated).
// The retry count check refuses an out-of-date in-memory copy, for example one read by another instance's recovery pass
// before a later attempt failed and put the job back to Queued with a higher count; delivering it would skip the retry
// backoff and write a retry count that is too low. The pause check refuses a hand-out to a paused consumer no matter how
// stale this node's pause snapshot is.
func (djRepo *DeliveryJobDBRepository) MarkJobInflight(deliveryJob *data.DeliveryJob) (err error) {
	currentTime := time.Now()
	err = transactionalSingleRowWriteExec(djRepo.db, emptyOps, "UPDATE job SET status = ?, incrementalTimeout = ?, statusChangedAt = ?, updatedAt = ? WHERE id like ? and status = ? and retryAttemptCount = ?"+jobNotPausedClause,
		args2SliceFnWrapper(data.JobInflight, deliveryJob.IncrementalTimeout, currentTime, currentTime, deliveryJob.ID, data.JobQueued, deliveryJob.RetryAttemptCount))
	if err == nil {
		deliveryJob.Status = data.JobInflight
		deliveryJob.StatusChangedAt = currentTime
		deliveryJob.UpdatedAt = currentTime
	}
	return err
}

// MarkJobDelivered sets the status of the job to Delivered if the job's current status is Inflight in the object and DB; else returns error
func (djRepo *DeliveryJobDBRepository) MarkJobDelivered(deliveryJob *data.DeliveryJob) error {
	return djRepo.updateJobStatus(deliveryJob, data.JobInflight, data.JobDelivered)
}

// MarkJobDead sets the status of the job to Dead if the job's current status is Inflight in the object and DB; else returns error
func (djRepo *DeliveryJobDBRepository) MarkJobDead(deliveryJob *data.DeliveryJob) error {
	return djRepo.updateJobStatus(deliveryJob, data.JobInflight, data.JobDead)
}

func (djRepo *DeliveryJobDBRepository) MarkQueuedJobAsDead(deliveryJob *data.DeliveryJob) error {
	return djRepo.updateJobStatus(deliveryJob, data.JobQueued, data.JobDead)
}

// MarkJobRetry increases the retry attempt count and sets the status of the job to Queued if the job's current status is Inflight in the object and DB; else returns error
func (djRepo *DeliveryJobDBRepository) MarkJobRetry(deliveryJob *data.DeliveryJob, earliestDelta time.Duration) (err error) {
	currentTime := time.Now()
	nextTime := currentTime.Add(earliestDelta)
	err = transactionalSingleRowWriteExec(djRepo.db, emptyOps, "UPDATE job SET status = ?, statusChangedAt = ?, updatedAt = ?, earliestNextAttemptAt = ?, retryAttemptCount = ? WHERE id like ? and status = ?", args2SliceFnWrapper(data.JobQueued, currentTime, currentTime, nextTime, deliveryJob.RetryAttemptCount+1, deliveryJob.ID, data.JobInflight))
	if err == nil {
		deliveryJob.Status = data.JobQueued
		deliveryJob.StatusChangedAt = currentTime
		deliveryJob.UpdatedAt = currentTime
		deliveryJob.EarliestNextAttemptAt = nextTime
		deliveryJob.RetryAttemptCount = deliveryJob.RetryAttemptCount + 1
	}
	return err
}

// MarkDeadJobAsInflight increases the retry attempt count and sets the status of the job to Queued if the job's current status is Dead in the object and DB; else returns error
func (djRepo *DeliveryJobDBRepository) MarkDeadJobAsInflight(deliveryJob *data.DeliveryJob) (err error) {
	currentTime := time.Now()
	err = transactionalSingleRowWriteExec(djRepo.db, emptyOps, "UPDATE job SET status = ?, incrementalTimeout = ?, statusChangedAt = ?, updatedAt = ?, earliestNextAttemptAt = ?, retryAttemptCount = ? WHERE id like ? and status = ?"+jobNotPausedClause, args2SliceFnWrapper(data.JobInflight, deliveryJob.IncrementalTimeout, currentTime, currentTime, currentTime, deliveryJob.RetryAttemptCount+1, deliveryJob.ID, data.JobDead))
	if err == nil {
		deliveryJob.Status = data.JobInflight
		deliveryJob.StatusChangedAt = currentTime
		deliveryJob.UpdatedAt = currentTime
		deliveryJob.EarliestNextAttemptAt = currentTime
		deliveryJob.RetryAttemptCount = deliveryJob.RetryAttemptCount + 1
	}
	return err
}

func (djRepo *DeliveryJobDBRepository) DeleteJobsForMessage(message *data.Message) error {
	err := transactionalWrites(djRepo.db, func(tx *sql.Tx) error {
		return inTransactionExec(tx, emptyOps, "DELETE FROM job WHERE messageId like ?", args2SliceFnWrapper(message.ID), 0)
	})
	return err
}

func (djRepo *DeliveryJobDBRepository) populateJobsWithMessage(jobs []*data.DeliveryJob) error {
	messageIDs := make([]string, 0, len(jobs))
	for _, job := range jobs {
		messageIDs = append(messageIDs, job.Message.ID.String())
	}
	messages, err := djRepo.mesageRepository.GetByIDs(messageIDs)
	if err == nil {
		messageMap := make(map[string]*data.Message)
		for _, message := range messages {
			messageMap[message.ID.String()] = message
		}
		for _, job := range jobs {
			job.Message = messageMap[job.Message.ID.String()]
		}
	}
	return err
}

func (djRepo *DeliveryJobDBRepository) getJobs(baseQuery string, message *data.Message, consumer *data.Consumer, args []interface{}) (jobs []*data.DeliveryJob, pagination *data.Pagination, err error) {
	jobs = make([]*data.DeliveryJob, 0)
	pagination = &data.Pagination{}
	scanArgs := func() []interface{} {
		job := &data.DeliveryJob{}
		job.Message = &data.Message{}
		job.Listener = &data.Consumer{}
		jobs = append(jobs, job)
		return []interface{}{&job.ID, &job.Message.ID, &job.Listener.ID, &job.Status, &job.DispatchReceivedAt, &job.RetryAttemptCount, &job.StatusChangedAt, &job.EarliestNextAttemptAt, &job.CreatedAt, &job.UpdatedAt, &job.Priority, &job.IncrementalTimeout}
	}
	err = queryRows(djRepo.db, baseQuery, args2SliceFnWrapper(args...), scanArgs)
	if err == nil {
		for _, job := range jobs {
			if consumer == nil {
				job.Listener, _ = djRepo.consumerRepository.GetByID(job.Listener.ID.String())
			} else {
				job.Listener = consumer
			}
			if message != nil {
				job.Message = message
			}
		}
		if message == nil {
			err = djRepo.populateJobsWithMessage(jobs)
		}
	}
	if err == nil {
		jobCount := len(jobs)
		if jobCount > 0 {
			pagination = data.NewPagination(jobs[jobCount-1], jobs[0])
		}
	}
	return jobs, pagination, err
}

func (djRepo *DeliveryJobDBRepository) getJobsForStatusAndDelta(status data.JobStatus, delta time.Duration, useStatusChangedAt bool) []*data.DeliveryJob {
	return djRepo.getJobsForStatusAndDeltaWithCustomQuery(status, delta, useStatusChangedAt, jobCommonSelectQuery, "")
}

func (djRepo *DeliveryJobDBRepository) getJobsForStatusAndDeltaWithCustomQuery(status data.JobStatus, delta time.Duration, useStatusChangedAt bool, jobQueryBase string, jobAlias string) []*data.DeliveryJob {
	jobs := make([]*data.DeliveryJob, 0)
	page := data.NewPagination(nil, nil)
	if delta > 0 {
		delta = -1 * delta
	}
	more := true
	dateCol := "earliestNextAttemptAt"
	if useStatusChangedAt {
		dateCol = "statusChangedAt"
	}
	orderBy := largePageSizeWithOrder
	aliasPrefix := ""
	if len(jobAlias) > 0 {
		orderBy = getOrderByClauseWithAlias(jobAlias, LIMIT_100_SUFFIX)
		aliasPrefix = jobAlias + "."
	}
	commonBaseQuery := jobQueryBase + fmt.Sprintf(" %sstatus = ? AND  %s%s <= ?", aliasPrefix, aliasPrefix, dateCol)
	log.Debug().Msgf("JobsForStatusAndDeltaWithCustomQuery for status %s common query: %s", status, commonBaseQuery)
	for more {
		baseQuery := commonBaseQuery + getPaginationQueryFragmentWithConfigurablePageSizeWithAlias(page, true, orderBy, jobAlias)
		pageJobs, pagination, err := djRepo.getJobs(baseQuery, nil, nil, appendWithPaginationArgs(page, status, time.Now().Add(delta)))
		if err == nil {
			jobs = append(jobs, pageJobs...)
			jobCount := len(pageJobs)
			if jobCount > 0 {
				page.Next = pagination.Next
			} else {
				more = false
			}
		} else {
			log.Error().Err(err).Msg(fmt.Sprint("error - could get list jobs (status, use status changed at date field) ", status, " ", useStatusChangedAt))
			more = false
		}
	}
	return jobs
}

func getDefaultErrorResponseForJobs() ([]*data.DeliveryJob, *data.Pagination, error) {
	return make([]*data.DeliveryJob, 0), &data.Pagination{}, ErrPaginationDeadlock
}

// GetJobsForMessage retrieves jobs created for a specific message
func (djRepo *DeliveryJobDBRepository) GetJobsForMessage(message *data.Message, page *data.Pagination) ([]*data.DeliveryJob, *data.Pagination, error) {
	if page == nil || (page.Next != nil && page.Previous != nil) {
		return getDefaultErrorResponseForJobs()
	}
	baseQuery := jobCommonSelectQuery + " messageId like ?" + getPaginationQueryFragmentWithConfigurablePageSize(page, true, largePageSizeWithOrder)
	return djRepo.getJobs(baseQuery, message, nil, appendWithPaginationArgs(page, message.ID.String()))
}

// getJobsForMessagesChunkSize bounds the number of message ids per IN() query so a single
// statement stays within driver placeholder/packet limits while collapsing what used to be
// one query per message into a handful of queries per prune batch. It is kept at MySQL's
// default eq_range_index_dive_limit (200): at or below it the optimizer dives the index per
// value and estimates rows accurately, so it reliably picks the jobs_by_message index; above
// it the optimizer falls back to index statistics and could mis-plan. The cost of the smaller
// chunk is only a few extra round-trips per page, negligible against the ~2000 this removes.
const getJobsForMessagesChunkSize = 200

// GetJobsForMessages retrieves all delivery jobs for the given message ids grouped by message id,
// issuing at most one query per getJobsForMessagesChunkSize ids. It exists for batch workloads
// such as pruning where GetJobsForMessage's one-query-per-message cost dominates runtime. The
// returned jobs have Listener populated; Message carries only its ID so callers that already hold
// the parent message can attach it without an extra lookup. The result holds every job for the
// whole id set at once, so peak memory is bounded by len(messageIDs) * consumers-per-channel.
// Generated with assistance from Claude AI
func (djRepo *DeliveryJobDBRepository) GetJobsForMessages(messageIDs []string) (map[string][]*data.DeliveryJob, error) {
	jobsByMessage := make(map[string][]*data.DeliveryJob, len(messageIDs))
	if len(messageIDs) == 0 {
		return jobsByMessage, nil
	}
	for start := 0; start < len(messageIDs); start += getJobsForMessagesChunkSize {
		end := min(start+getJobsForMessagesChunkSize, len(messageIDs))
		chunk := messageIDs[start:end]
		query := jobCommonSelectQuery + " messageId IN (" + placeholders(len(chunk)) + ")"
		args := make([]interface{}, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		chunkJobs := make([]*data.DeliveryJob, 0, len(chunk))
		scanArgs := func() []interface{} {
			job := &data.DeliveryJob{}
			job.Message = &data.Message{}
			job.Listener = &data.Consumer{}
			chunkJobs = append(chunkJobs, job)
			return []interface{}{&job.ID, &job.Message.ID, &job.Listener.ID, &job.Status, &job.DispatchReceivedAt, &job.RetryAttemptCount, &job.StatusChangedAt, &job.EarliestNextAttemptAt, &job.CreatedAt, &job.UpdatedAt, &job.Priority, &job.IncrementalTimeout}
		}
		if err := queryRows(djRepo.db, query, args2SliceFnWrapper(args...), scanArgs); err != nil {
			log.Error().Err(err).Msg("error - could not batch list jobs for messages")
			return nil, err
		}
		for _, job := range chunkJobs {
			listener, listenerErr := djRepo.consumerRepository.GetByID(job.Listener.ID.String())
			if listenerErr != nil {
				// Prune archives before it deletes; a missing listener here means the job would be
				// archived with a null consumer and then removed, so surface it rather than swallow.
				log.Error().Err(listenerErr).Str("jobId", job.ID.String()).Str("consumerId", job.Listener.ID.String()).Msg("error - could not load listener for job while batch listing jobs for messages")
			} else {
				job.Listener = listener
			}
			msgID := job.Message.ID.String()
			jobsByMessage[msgID] = append(jobsByMessage[msgID], job)
		}
	}
	return jobsByMessage, nil
}

// RequeueDeadJobsForConsumer queues up dead jobs for a specific consumer; returns rows affected
func (djRepo *DeliveryJobDBRepository) RequeueDeadJobsForConsumer(consumer *data.Consumer) (int64, error) {
	currentTime := time.Now()
	var rowsAffected int64
	err := transactionalWrites(djRepo.db, func(tx *sql.Tx) error {
		result, execErr := tx.Exec("UPDATE job SET status = ?, statusChangedAt = ?, updatedAt = ?, retryAttemptCount = ? WHERE consumerId like ? and status = ?",
			data.JobQueued, currentTime, currentTime, 0, consumer.ID, data.JobDead)
		if execErr != nil {
			return execErr
		}
		rowsAffected, execErr = result.RowsAffected()
		return execErr
	})
	return rowsAffected, err
}

// RequeueDeadJob queues up a dead job; returns rows affected
func (djRepo *DeliveryJobDBRepository) RequeueDeadJob(job *data.DeliveryJob) (int64, error) {
	currentTime := time.Now()
	var rowsAffected int64
	err := transactionalWrites(djRepo.db, func(tx *sql.Tx) error {
		result, execErr := tx.Exec("UPDATE job SET status = ?, statusChangedAt = ?, updatedAt = ?, retryAttemptCount = ? WHERE id like ? and status = ?",
			data.JobQueued, currentTime, currentTime, 0, job.ID, data.JobDead)
		if execErr != nil {
			return execErr
		}
		rowsAffected, execErr = result.RowsAffected()
		if execErr == nil && rowsAffected == 0 {
			return ErrNoRowsUpdated
		}
		return execErr
	})
	return rowsAffected, err
}

// GetJobsForConsumer retrieves DeliveryJob created for delivery to a customer and it has to be filtered by a specific status
func (djRepo *DeliveryJobDBRepository) GetJobsForConsumer(consumer *data.Consumer, jobStatus data.JobStatus, page *data.Pagination) ([]*data.DeliveryJob, *data.Pagination, error) {
	if page == nil || (page.Next != nil && page.Previous != nil) {
		return getDefaultErrorResponseForJobs()
	}
	baseQuery := jobCommonSelectQuery + " consumerId like ? AND status = ?" + getPaginationQueryFragmentWithConfigurablePageSize(page, true, pageSizeWithOrder)
	return djRepo.getJobs(baseQuery, nil, consumer, appendWithPaginationArgs(page, consumer.ID.String(), jobStatus))
}

// prioritizedJobsForConsumerQuery backs GetPrioritizedJobsForConsumer (and its plan
// regression test). It uses `=` (not `like`) on consumerId so the equality lets the DB
// satisfy the ORDER BY from the job_consumer_status_priority index (migration 000013)
// instead of filesorting the consumer's entire QUEUED backlog -> O(backlog) latency ->
// 504 for busy consumers. A `like` on the leading column is treated as a range, which
// defeats the index-ordered sort. consumerId is always an exact xid, so `=` is equivalent.
const prioritizedJobsForConsumerQuery = jobCommonSelectQuery + " consumerId = ? AND status = ? ORDER BY priority DESC, createdAt DESC, id DESC LIMIT ?"

// GetPrioritizedJobsForConsumer retrieves DeliveryJob created for delivery to a customer and it has to be filtered by a specific status and ordered by message priority
func (djRepo *DeliveryJobDBRepository) GetPrioritizedJobsForConsumer(consumer *data.Consumer, jobStatus data.JobStatus, pageSize int) ([]*data.DeliveryJob, error) {
	jobs, _, err := djRepo.getJobs(prioritizedJobsForConsumerQuery, nil, consumer, args2SliceFnWrapper(consumer.ID.String(), jobStatus, pageSize)())
	return jobs, err
}

// GetJobsInflightSince retrieves jobs in inflight status since the delta duration
func (djRepo *DeliveryJobDBRepository) GetJobsInflightSince(delta time.Duration) []*data.DeliveryJob {
	return djRepo.getJobsForStatusAndDelta(data.JobInflight, delta, true)
}

// GetJobsReadyForInflightSince retrieves jobs in queued status and earliestNextAttemptAt < `now`-delta
func (djRepo *DeliveryJobDBRepository) GetJobsReadyForInflightSince(delta time.Duration, retryThreshold int) []*data.DeliveryJob {
	query := fmt.Sprintf(`%s (retryAttemptCount >= %d OR consumerId NOT IN (SELECT id FROM consumer WHERE type = %d)) AND`,
		jobCommonSelectQuery, retryThreshold, data.PullConsumer)
	return djRepo.getJobsForStatusAndDeltaWithCustomQuery(data.JobQueued, delta, false, query, "")
}

// GetByID loads the delivery job with specified id if it exists, else returns an error
func (djRepo *DeliveryJobDBRepository) GetByID(id string) (job *data.DeliveryJob, err error) {
	job = &data.DeliveryJob{}
	var messageID string
	var consumerID string
	err = querySingleRow(djRepo.db, jobCommonSelectQuery+" id like ?", args2SliceFnWrapper(id),
		args2SliceFnWrapper(&job.ID, &messageID, &consumerID, &job.Status, &job.DispatchReceivedAt, &job.RetryAttemptCount, &job.StatusChangedAt,
			&job.EarliestNextAttemptAt, &job.CreatedAt, &job.UpdatedAt, &job.Priority, &job.IncrementalTimeout))
	if err == sql.ErrNoRows {
		// The job may be parked (its consumer is or was paused); a parked job is returned with Status data.JobParked
		if parkedJob, parkedErr := loadParkedJobByID(djRepo.db, djRepo.mesageRepository, djRepo.consumerRepository, id); parkedErr == nil {
			return parkedJob, nil
		}
		return job, err
	}
	if err == nil {
		job.Message, err = djRepo.mesageRepository.GetByID(messageID)
	}
	if err == nil {
		job.Listener, err = djRepo.consumerRepository.GetByID(consumerID)
	}
	return job, err
}

type Channel_ID string
type Consumer_ID string

func (djRepo *DeliveryJobDBRepository) GetJobStatusCountsGroupedByConsumer() (map[Channel_ID]map[Consumer_ID][]*data.StatusCount[data.JobStatus], error) {
	type statusRow struct {
		channelId  string
		consumerId string
		status     data.JobStatus
		count      int
		oldest     string
		newest     string
	}
	rows := make([]*statusRow, 0)
	query := `SELECT c.channelId, j.consumerId, j.status, j.j_count, j.min_statusChangedAt, j.max_statusChangedAt
FROM
(
    SELECT consumerId, status, count(id) j_count, min(statusChangedAt) min_statusChangedAt, max(statusChangedAt) max_statusChangedAt
    FROM job
    GROUP BY consumerId, status
) j
JOIN consumer c
ON j.consumerId = c.id`
	scanStatusCount := func() []interface{} {
		statusCount := &statusRow{}
		rows = append(rows, statusCount)
		return []interface{}{&statusCount.channelId, &statusCount.consumerId, &statusCount.status, &statusCount.count, &statusCount.oldest, &statusCount.newest}
	}
	err := queryRows(djRepo.db, query, nilArgs, scanStatusCount)
	if err == nil {
		// Parked jobs are not in the job table; report them under the virtual PARKED status
		err = queryRows(djRepo.db, parkedCountsQuery, nilArgs, func() []interface{} {
			statusCount := &statusRow{status: data.JobParked}
			rows = append(rows, statusCount)
			return []interface{}{&statusCount.channelId, &statusCount.consumerId, &statusCount.count, &statusCount.oldest, &statusCount.newest}
		})
	}
	log.Info().Msg("Query: " + query + "; Status rows: " + strconv.Itoa(len(rows)))
	result := make(map[Channel_ID]map[Consumer_ID][]*data.StatusCount[data.JobStatus])
	if err == nil {
		for _, row := range rows {
			channelID := Channel_ID(row.channelId)
			consumerID := Consumer_ID(row.consumerId)
			if _, ok := result[channelID]; !ok {
				result[channelID] = make(map[Consumer_ID][]*data.StatusCount[data.JobStatus])
			}
			if _, ok := result[channelID][consumerID]; !ok {
				result[channelID][consumerID] = make([]*data.StatusCount[data.JobStatus], 0)
			}
			result[channelID][consumerID] = append(result[channelID][consumerID], &data.StatusCount[data.JobStatus]{
				Status:              row.status,
				Count:               row.count,
				OldestItemTimestamp: row.oldest,
				NewestItemTimestamp: row.newest,
			})
		}
	}
	// The following log is for local dev/testing only
	// log.Info().Msg("Result: " + fmt.Sprint(result))
	return result, err
}

// DeleteDeadJobsForConsumer deletes dead jobs for a consumer where retry is exhausted; returns rows affected
func (djRepo *DeliveryJobDBRepository) DeleteDeadJobsForConsumer(consumer *data.Consumer, maxRetryCount uint) (int64, error) {
	var rowsAffected int64
	err := transactionalWrites(djRepo.db, func(tx *sql.Tx) error {
		result, execErr := tx.Exec("DELETE FROM job WHERE consumerId = ? AND status = ? AND retryAttemptCount >= ?",
			consumer.ID, data.JobDead, maxRetryCount)
		if execErr != nil {
			return execErr
		}
		rowsAffected, execErr = result.RowsAffected()
		return execErr
	})
	return rowsAffected, err
}

// purgeJobsBatchSize bounds how many rows one transaction deletes when purging a consumer's jobs, so purging a large
// backlog does not hold locks on job or job_parking for long
var purgeJobsBatchSize int64 = 5000

// PurgeJobsForConsumer deletes every job of the consumer, in any status, from both job and job_parking, in committed
// batches of purgeJobsBatchSize. DEAD jobs are deleted first so their count can be reported separately for the DLQ
// summary. Messages are left alone; the pruner removes a message once it has no undelivered or parked jobs. If the
// call is interrupted the committed batches stay deleted, so calling it again continues from there.
func (djRepo *DeliveryJobDBRepository) PurgeJobsForConsumer(consumer *data.Consumer) (deletedCount int64, deadCount int64, err error) {
	deadCount, err = djRepo.deleteInBatches("DELETE FROM job WHERE id IN (SELECT id FROM (SELECT id FROM job WHERE consumerId = ? AND status = ? LIMIT ?) AS batch)",
		consumer.ID, data.JobDead)
	deletedCount = deadCount
	if err != nil {
		return deletedCount, deadCount, err
	}
	var count int64
	count, err = djRepo.deleteInBatches("DELETE FROM job WHERE id IN (SELECT id FROM (SELECT id FROM job WHERE consumerId = ? LIMIT ?) AS batch)", consumer.ID)
	deletedCount += count
	if err != nil {
		return deletedCount, deadCount, err
	}
	count, err = djRepo.deleteInBatches("DELETE FROM job_parking WHERE seq IN (SELECT seq FROM (SELECT seq FROM job_parking WHERE consumerId = ? LIMIT ?) AS batch)", consumer.ID)
	deletedCount += count
	return deletedCount, deadCount, err
}

// deleteInBatches runs a DELETE whose last placeholder is the batch LIMIT, one committed transaction per batch, until a
// batch deletes fewer rows than the batch size. The LIMIT sits in a derived table because MySQL rejects LIMIT directly
// inside an IN subquery.
func (djRepo *DeliveryJobDBRepository) deleteInBatches(query string, args ...interface{}) (int64, error) {
	var total int64
	batchArgs := append(args, purgeJobsBatchSize)
	for {
		var rowsAffected int64
		err := transactionalWrites(djRepo.db, func(tx *sql.Tx) error {
			result, execErr := tx.Exec(query, batchArgs...)
			if execErr != nil {
				return execErr
			}
			rowsAffected, execErr = result.RowsAffected()
			return execErr
		})
		if err != nil {
			return total, err
		}
		total += rowsAffected
		if rowsAffected < purgeJobsBatchSize {
			return total, nil
		}
	}
}

// DeleteDeadJob deletes a single dead job where retry is exhausted; returns rows affected (0 or 1)
func (djRepo *DeliveryJobDBRepository) DeleteDeadJob(job *data.DeliveryJob, maxRetryCount uint) (int64, error) {
	var rowsAffected int64
	err := transactionalWrites(djRepo.db, func(tx *sql.Tx) error {
		result, execErr := tx.Exec("DELETE FROM job WHERE id = ? AND status = ? AND retryAttemptCount >= ?",
			job.ID, data.JobDead, maxRetryCount)
		if execErr != nil {
			return execErr
		}
		rowsAffected, execErr = result.RowsAffected()
		return execErr
	})
	return rowsAffected, err
}

// GetDeadJobCountsSinceCheckpoint returns dead job counts per consumer since the given timestamp
func (djRepo *DeliveryJobDBRepository) GetDeadJobCountsSinceCheckpoint(since time.Time) (map[string]int64, error) {
	result := make(map[string]int64)
	type countRow struct {
		consumerID string
		count      int64
	}
	rows := make([]*countRow, 0)
	scanArgs := func() []interface{} {
		row := &countRow{}
		rows = append(rows, row)
		return []interface{}{&row.consumerID, &row.count}
	}
	err := queryRows(djRepo.db, "SELECT consumerId, COUNT(id) FROM job WHERE status = ? AND statusChangedAt > ? GROUP BY consumerId",
		args2SliceFnWrapper(data.JobDead, since), scanArgs)
	if err != nil {
		return result, err
	}
	for _, row := range rows {
		result[row.consumerID] = row.count
	}
	return result, nil
}

// GetQueuedJobsByIDs loads the jobs with the given ids that are currently QUEUED, with message and listener
// populated. Unknown and non-QUEUED ids are skipped. Ids are queried in chunks of getJobsForMessagesChunkSize.
func (djRepo *DeliveryJobDBRepository) GetQueuedJobsByIDs(ids []string) ([]*data.DeliveryJob, error) {
	result := make([]*data.DeliveryJob, 0, len(ids))
	for start := 0; start < len(ids); start += getJobsForMessagesChunkSize {
		end := min(start+getJobsForMessagesChunkSize, len(ids))
		chunk := ids[start:end]
		args := make([]interface{}, 0, len(chunk)+1)
		for _, id := range chunk {
			args = append(args, id)
		}
		args = append(args, data.JobQueued)
		query := jobCommonSelectQuery + " id IN (" + placeholders(len(chunk)) + ") AND status = ?"
		jobs, _, err := djRepo.getJobs(query, nil, nil, args)
		if err != nil {
			return nil, err
		}
		result = append(result, jobs...)
	}
	return result, nil
}

// CountJobsForConsumer returns the number of jobs of one consumer (internal id) in the given status
func (djRepo *DeliveryJobDBRepository) CountJobsForConsumer(consumerInternalID string, jobStatus data.JobStatus) (count int64, err error) {
	err = djRepo.db.QueryRow("SELECT COUNT(*) FROM job WHERE consumerId = ? AND status = ?", consumerInternalID, jobStatus).Scan(&count)
	return count, err
}

// NewDeliveryJobRepository creates a new instance of DeliveryJobRepository
func NewDeliveryJobRepository(db *sql.DB, msgRepo MessageRepository, consumerRepo ConsumerRepository) DeliveryJobRepository {
	return &DeliveryJobDBRepository{db: db, mesageRepository: msgRepo, consumerRepository: consumerRepo}
}
