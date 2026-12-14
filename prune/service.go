package prune

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/newscred/webhook-broker/config"
	"github.com/newscred/webhook-broker/storage"
	"github.com/newscred/webhook-broker/storage/data"
	"github.com/rs/xid"
	"github.com/rs/zerolog/log"
	"gocloud.dev/blob"
)

// ArchiveDirector fans archive writes out to the local and (optional) remote archive managers.
type ArchiveDirector struct {
	LocalArchiveManager  *ArchiveWriteManager
	RemoteArchiveManager *ArchiveWriteManager
}

// ShouldCommit reports whether any open archive segment has reached its size limit.
func (director *ArchiveDirector) ShouldCommit() bool {
	if director.RemoteArchiveManager != nil && director.RemoteArchiveManager.ShouldCommit() {
		return true
	}
	return director.LocalArchiveManager.ShouldCommit()
}

// Commit makes every open archive segment durable. Both managers are always committed so that neither is
// left as an unpublished temp object; a non-nil error means the archived data must not be deleted.
func (director *ArchiveDirector) Commit() error {
	var remoteErr error
	if director.RemoteArchiveManager != nil {
		remoteErr = director.RemoteArchiveManager.Commit()
	}
	return errors.Join(remoteErr, director.LocalArchiveManager.Commit())
}

// Close commits any open archive segments, logging failures.
func (director *ArchiveDirector) Close() {
	if err := director.Commit(); err != nil {
		log.Error().Err(err).Msg("failed to commit archive while closing")
	}
}

// buildArchiveBaseName returns `<node>_<utc timestamp>_<runID>`. The run ID keeps runs that start in the
// same second with the same export node name from writing (and overwriting) the same objects.
func buildArchiveBaseName(pruneConfig config.MessagePruningConfig, runID string) string {
	now := time.Now().UTC().Format("2006_01_02T15_04_05Z")
	return fmt.Sprintf("%s_%s_%s", pruneConfig.GetExportNodeName(), now, runID)
}

func buildRemoteObjectName(pruneConfig config.MessagePruningConfig, runID string) string {
	objectName := buildArchiveBaseName(pruneConfig, runID) + ".jsonl"
	if len(pruneConfig.GetRemoteFilePrefix()) > 0 {
		objectName = fmt.Sprintf("%s/%s", pruneConfig.GetRemoteFilePrefix(), objectName)
	}
	return objectName
}

var (
	newRunID = func() string { return xid.New().String() }

	initLocalArchiveManager = func(pruneConfig config.MessagePruningConfig, runID string) (*ArchiveWriteManager, error) {
		dirPath := fmt.Sprintf("file://%s/%s", pruneConfig.GetExportPath(), pruneConfig.GetRemoteFilePrefix())
		objectName := "local_" + buildArchiveBaseName(pruneConfig, runID) + ".jsonl"
		log.Info().Msgf("Local archive path: %s, object name: %s", dirPath, objectName)
		fileBucket, err := blob.OpenBucket(context.Background(), dirPath+"?no_tmp_dir=1")
		if err != nil {
			return nil, fmt.Errorf("failed to open local archive file: %w", err)
		}
		log.Debug().Msgf("Local archive file opened: %s", dirPath)
		return NewArchiveWriteManager(NewBlobBucket(fileBucket),
			objectName, int64(pruneConfig.GetMaxArchiveFileSizeInMB())*1024*1024)
	}

	initRemoteArchiveManager = func(pruneConfig config.MessagePruningConfig, runID string) (*ArchiveWriteManager, error) {
		if pruneConfig.GetRemoteExportURL() == nil {
			return nil, nil
		}
		objectName := buildRemoteObjectName(pruneConfig, runID)
		ctx := context.Background()
		var bucket *blob.Bucket
		var err error
		bucket, err = blob.OpenBucket(ctx, pruneConfig.GetRemoteExportURL().String())
		if err != nil {
			return nil, fmt.Errorf("failed to open remote bucket: %w", err)
		}
		return NewArchiveWriteManager(NewBlobBucket(bucket), objectName, int64(pruneConfig.GetMaxArchiveFileSizeInMB())*1024*1024)
	}

	initArchiveDirector = func(config config.MessagePruningConfig) (*ArchiveDirector, error) {
		runID := newRunID()
		log.Info().Str("runId", runID).Msg("Initializing prune archive")
		localArchiveManager, err := initLocalArchiveManager(config, runID)
		if err != nil {
			return nil, err
		}
		log.Info().Msg("Local archive manager initialized")
		remoteArchiveManager, err := initRemoteArchiveManager(config, runID)
		if err != nil {
			return nil, err
		}
		log.Info().Msg("Remote archive manager initialized")
		return &ArchiveDirector{
			LocalArchiveManager:  localArchiveManager,
			RemoteArchiveManager: remoteArchiveManager,
		}, nil
	}

	archiveMessage = func(message *data.Message, jobs []*data.DeliveryJob, director *ArchiveDirector) error {
		archiveData := struct {
			Message *data.Message       `json:"message"`
			Jobs    []*data.DeliveryJob `json:"jobs"`
		}{
			Message: message,
			Jobs:    jobs,
		}
		jsonData, err := json.Marshal(archiveData)
		if err != nil {
			return fmt.Errorf("failed to marshal message and jobs to JSON: %w", err)
		}
		jsonStr := string(jsonData) + "\n"

		_, err = director.LocalArchiveManager.Write(context.Background(), jsonStr)
		if err != nil {
			return fmt.Errorf("failed to write message and jobs to local archive: %w", err)
		}
		if director.RemoteArchiveManager != nil {
			_, err = director.RemoteArchiveManager.Write(context.Background(), jsonStr)
			if err != nil {
				return fmt.Errorf("failed to write message and jobs to remote archive: %w", err)
			}
		}

		return nil
	}

	getJobsForMessages = func(dataAccessor storage.DataAccessor, messageIDs []string) (map[string][]*data.DeliveryJob, error) {
		return dataAccessor.GetDeliveryJobRepository().GetJobsForMessages(messageIDs)
	}
)

var (
	// pruneBatchSize is the number of messages loaded, archived and queued for deletion per iteration.
	pruneBatchSize = 1000
	// maxUncommittedMessages bounds how many archived-but-not-yet-deleted messages may accumulate before
	// the open archive segments are committed and those rows deleted. It caps the rework (not data loss)
	// caused by an unclean kill, at the cost of producing more, smaller archive segments.
	maxUncommittedMessages = 10000
	// deleteChunkSize is the number of messages removed per delete transaction after a commit.
	deleteChunkSize = 1000
	currentTime     = time.Now
)

const (
	stopReasonCompleted     = "completed"
	stopReasonBudget        = "run budget exhausted"
	stopReasonCancelled     = "cancelled"
	stopReasonError         = "error"
	pruneTimeLayoutForField = time.RFC3339
)

// PruneMessages archives and then deletes messages whose jobs are all delivered and that were created more
// than the configured retention period before the run started.
//
// The eligibility cutoff is fixed when the run starts and the scan walks the eligible range once, newest
// first, using a (createdAt, id) cursor, so a run always terminates. Archived messages are deleted only after
// the archive segment holding them has been committed. When ctx is cancelled (e.g. SIGTERM) or the configured
// run budget is used up, the run commits what it has archived, deletes those messages and returns nil.
func PruneMessages(ctx context.Context, dataAccessor storage.DataAccessor, config config.MessagePruningConfig) error {
	if !config.IsPruningEnabled() {
		log.Info().Msg("Pruning is disabled, so skipping")
		return nil
	}

	runCtx := ctx
	if budget := config.GetMaxRunDuration(); budget > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, budget)
		defer cancel()
	}

	archiveDirector, err := initArchiveDirector(config)
	if err != nil {
		return err
	}
	defer archiveDirector.Close()

	startedAt := currentTime()
	run := &pruneRun{
		dataAccessor: dataAccessor,
		director:     archiveDirector,
		cutoff:       startedAt.Add(-time.Duration(config.GetMessageRetentionDays()) * 24 * time.Hour),
		startedAt:    startedAt,
	}
	return run.execute(runCtx)
}

type pruneRun struct {
	dataAccessor   storage.DataAccessor
	director       *ArchiveDirector
	cutoff         time.Time
	startedAt      time.Time
	pendingDeletes []string
	batches        int
	archived       int
	deleted        int
	// Delete failures after a successful commit do not stop the run; they are summarized in finish.
	deleteFailedChunks   int
	deleteFailedMessages int
	firstDeleteErr       error
}

func (run *pruneRun) execute(ctx context.Context) error {
	log.Info().Str("cutoff", run.cutoff.UTC().Format(pruneTimeLayoutForField)).Msg("Starting prune run")
	var cursor *data.Cursor
	for {
		if ctx.Err() != nil {
			return run.finish(stopReasonFor(ctx), nil)
		}
		fetchStart := time.Now()
		messages, next, err := run.dataAccessor.GetMessageRepository().GetPrunableMessages(ctx, run.cutoff, cursor, pruneBatchSize)
		fetchDuration := time.Since(fetchStart)
		if err != nil {
			if ctx.Err() != nil {
				return run.finish(stopReasonFor(ctx), nil)
			}
			return run.finish(stopReasonError, fmt.Errorf("failed to load messages to prune: %w", err))
		}
		if len(messages) == 0 {
			log.Info().Dur("fetchDuration", fetchDuration).Msg("No messages to prune")
			return run.finish(stopReasonCompleted, nil)
		}
		if err := run.archiveBatch(messages, fetchDuration); err != nil {
			return run.finish(stopReasonError, err)
		}
		cursor = next
		if run.director.ShouldCommit() || len(run.pendingDeletes) >= maxUncommittedMessages {
			if err := run.commit(); err != nil {
				return run.finish(stopReasonError, err)
			}
		}
	}
}

func (run *pruneRun) archiveBatch(messages []*data.Message, fetchDuration time.Duration) error {
	archiveStart := time.Now()
	messageIDs := make([]string, len(messages))
	for i, message := range messages {
		messageIDs[i] = message.ID.String()
	}
	// Batch-load jobs for the whole page in a few IN() queries, then attach the parent message so the
	// archived payload keeps its shape.
	jobsByMessage, err := getJobsForMessages(run.dataAccessor, messageIDs)
	if err != nil {
		return err
	}
	jobCount := 0
	for _, message := range messages {
		jobs := jobsByMessage[message.ID.String()]
		for _, job := range jobs {
			job.Message = message
		}
		jobCount += len(jobs)
		log.Debug().Msgf("Archiving message %s with %d jobs", message.ID, len(jobs))
		if archiveErr := archiveMessage(message, jobs, run.director); archiveErr != nil {
			return fmt.Errorf("failed to archive message %s: %w", message.ID, archiveErr)
		}
		run.pendingDeletes = append(run.pendingDeletes, message.ID.String())
		run.archived++
	}
	run.batches++
	oldest := messages[len(messages)-1]
	log.Info().
		Int("batch", run.batches).
		Int("messages", len(messages)).
		Int("jobs", jobCount).
		Str("newestMessageId", messages[0].ID.String()).
		Str("oldestMessageId", oldest.ID.String()).
		Str("oldestCreatedAt", oldest.CreatedAt.UTC().Format(pruneTimeLayoutForField)).
		Dur("fetchDuration", fetchDuration).
		Dur("archiveDuration", time.Since(archiveStart)).
		Int("uncommitted", len(run.pendingDeletes)).
		Msg("Archived prune batch")
	return nil
}

// commit makes the open archive segments durable and only then deletes the messages they contain. If the
// archive cannot be committed the pending messages are forgotten (left in the database) so that they are
// never deleted without a durable archive; the next run archives them again. A failed delete chunk is
// logged and skipped: its messages stay in the database (and are re-archived next run) while the remaining
// chunks are still deleted. Only an archive commit failure is returned.
func (run *pruneRun) commit() error {
	commitStart := time.Now()
	if err := run.director.Commit(); err != nil {
		left := len(run.pendingDeletes)
		run.pendingDeletes = nil
		return fmt.Errorf("archive commit failed, left %d archived messages in the database: %w", left, err)
	}
	deletedNow := 0
	msgRepo := run.dataAccessor.GetMessageRepository()
	for start := 0; start < len(run.pendingDeletes); start += deleteChunkSize {
		chunk := run.pendingDeletes[start:min(start+deleteChunkSize, len(run.pendingDeletes))]
		// Not the run context: once the archive is committed the delete must still run while stopping.
		if err := msgRepo.DeleteMessagesAndJobs(context.Background(), chunk); err != nil {
			// e.g. a message picked up a job_parking row (ON DELETE RESTRICT) after it was fetched.
			log.Warn().Err(err).Int("messages", len(chunk)).Str("firstMessageId", chunk[0]).Msg("failed to delete archived messages chunk; leaving them in the database")
			run.deleteFailedChunks++
			run.deleteFailedMessages += len(chunk)
			if run.firstDeleteErr == nil {
				run.firstDeleteErr = err
			}
			continue
		}
		deletedNow += len(chunk)
		run.deleted += len(chunk)
	}
	run.pendingDeletes = nil
	if deletedNow > 0 {
		log.Info().Int("deleted", deletedNow).Dur("duration", time.Since(commitStart)).Msg("Committed prune archive and deleted messages")
	}
	return nil
}

func (run *pruneRun) deleteError() error {
	if run.firstDeleteErr == nil {
		return nil
	}
	return fmt.Errorf("failed to delete %d archived messages in %d chunk(s); they remain in the database: %w",
		run.deleteFailedMessages, run.deleteFailedChunks, run.firstDeleteErr)
}

// finish commits outstanding work, logs the run summary (the single place a run's error is logged) and
// returns the run's error. cause is returned unchanged when nothing else failed, so callers can compare it.
func (run *pruneRun) finish(reason string, cause error) error {
	var commitErr error
	if len(run.pendingDeletes) > 0 || cause == nil {
		commitErr = run.commit()
	}
	errs := make([]error, 0, 3)
	for _, err := range []error{cause, commitErr, run.deleteError()} {
		if err != nil {
			errs = append(errs, err)
		}
	}
	var runErr error
	switch len(errs) {
	case 0:
	case 1:
		runErr = errs[0]
	default:
		runErr = errors.Join(errs...)
	}

	event := log.Info()
	if runErr != nil {
		event = log.Error().Err(runErr)
	} else if reason == stopReasonCancelled {
		event = log.Warn()
	}
	event.
		Str("stopReason", reason).
		Int("batches", run.batches).
		Int("archived", run.archived).
		Int("deleted", run.deleted).
		Int("deleteFailed", run.deleteFailedMessages).
		Dur("duration", time.Since(run.startedAt)).
		Msg("Prune run finished")
	return runErr
}

func stopReasonFor(ctx context.Context) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return stopReasonBudget
	}
	return stopReasonCancelled
}
