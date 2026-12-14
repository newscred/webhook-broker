package prune

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/newscred/webhook-broker/config"
	configmocks "github.com/newscred/webhook-broker/config/mocks"
	"github.com/newscred/webhook-broker/storage"
	"github.com/newscred/webhook-broker/storage/data"
	storagemocks "github.com/newscred/webhook-broker/storage/mocks"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"gocloud.dev/blob/memblob"
)

const (
	retentionInDays = 7
)

var (
	migrationLocation, _ = filepath.Abs("../migration/sqls/")
	defaultMigrationConf = &storage.MigrationConfig{MigrationEnabled: true, MigrationSource: "file://" + migrationLocation}
	dataAccessor         storage.DataAccessor
	dbConfig             *config.Config
)

func TestMain(m *testing.M) {
	// Setup DB and migration
	os.Remove("./webhook-broker.sqlite3")
	dbConfig, _ = config.GetAutoConfiguration()
	var dbErr error
	dataAccessor, dbErr = storage.GetNewDataAccessor(dbConfig, defaultMigrationConf, dbConfig)
	if dbErr == nil {
		defer dataAccessor.Close()
		m.Run()
	}
}

func getMockedPruneConfig(t *testing.T) *configmocks.MessagePruningConfig {
	return getConfigurableMockedPruneConfig(t, true)
}

func getConfigurableMockedPruneConfig(t *testing.T, pruneEnabled bool) *configmocks.MessagePruningConfig {
	return buildMockedPruneConfig(t, pruneEnabled, 0)
}

func buildMockedPruneConfig(t *testing.T, pruneEnabled bool, runBudget time.Duration) *configmocks.MessagePruningConfig {
	mockedPruneConfig := new(configmocks.MessagePruningConfig)
	safeTestName := strings.ReplaceAll(t.Name(), "/", "_")
	mockedPruneConfig.On("GetExportNodeName").Return(safeTestName + "_testdump")
	cwd, _ := os.Getwd()
	absoluteCwd, err := filepath.Abs(cwd)
	if err != nil {
		t.Fatal(err)
	}
	log.Info().Msgf("Absolute CWD: %s", absoluteCwd)
	log.Info().Msgf("Safe Test Name: %s", safeTestName)
	mockedPruneConfig.On("GetExportPath").Return(absoluteCwd)
	mockedPruneConfig.On("GetMaxArchiveFileSizeInMB").Return(uint(10))
	mockedPruneConfig.On("GetMessageRetentionDays").Return(uint(retentionInDays))
	fileURL := &url.URL{Scheme: "file", Path: absoluteCwd}
	mockedPruneConfig.On("GetRemoteExportURL").Return(fileURL)
	mockedPruneConfig.On("GetRemoteFilePrefix").Return(".unit-test-data")
	mockedPruneConfig.On("IsPruningEnabled").Return(pruneEnabled)
	mockedPruneConfig.On("GetMaxRunDuration").Return(runBudget).Maybe()
	return mockedPruneConfig
}

func createMockDataAccessorWrapper(dataAccessor storage.DataAccessor, msgRepo storage.MessageRepository, djRepo storage.DeliveryJobRepository) *storagemocks.DataAccessor {
	mockDataAccessor := new(storagemocks.DataAccessor)
	if djRepo == nil {
		mockDataAccessor.On("GetDeliveryJobRepository").Return(dataAccessor.GetDeliveryJobRepository())
	} else {
		mockDataAccessor.On("GetDeliveryJobRepository").Return(djRepo)
	}
	if msgRepo == nil {
		mockDataAccessor.On("GetMessageRepository").Return(dataAccessor.GetMessageRepository())
	} else {
		mockDataAccessor.On("GetMessageRepository").Return(msgRepo)
	}
	return mockDataAccessor
}

func TestPruneMessages(t *testing.T) {
	producer, channel, consumers := storage.SetupMessageDependencyFixture(dataAccessor.GetProducerRepository(), dataAccessor.GetChannelRepository(), dataAccessor.GetConsumerRepository(), "prune-service-consumer")
	t.Run("Success", func(t *testing.T) {
		pruneConfig := getMockedPruneConfig(t)
		storage.SetupPruneableMessageFixture(dataAccessor, channel, producer, consumers, (24*retentionInDays+1)*60*60)
		storage.SetupPruneableMessageFixture(dataAccessor, channel, producer, consumers, (24*retentionInDays+1)*60*60)
		storage.SetupPruneableMessageFixture(dataAccessor, channel, producer, consumers, (24*retentionInDays+1)*60*60)
		msgs, _, err := dataAccessor.GetMessageRepository().GetMessagesForChannel(channel.ChannelID, &data.Pagination{})
		assert.Nil(t, err)
		assert.Len(t, msgs, 3)
		err = PruneMessages(context.Background(), dataAccessor, pruneConfig)
		assert.Nil(t, err)
		archived := readArchivedSegments(t, "local_"+strings.ReplaceAll(t.Name(), "/", "_")+"_testdump_")
		for _, msg := range msgs {
			assert.Contains(t, archived, msg.ID.String(), "deleted message must be in a committed local archive segment")
		}
		msgs, _, err = dataAccessor.GetMessageRepository().GetMessagesForChannel(channel.ChannelID, &data.Pagination{})
		assert.Nil(t, err)
		assert.Len(t, msgs, 0)
	})
	storage.SetupPruneableMessageFixture(dataAccessor, channel, producer, consumers, (24*retentionInDays+1)*60*60)
	msgs, _, err := dataAccessor.GetMessageRepository().GetMessagesForChannel(channel.ChannelID, &data.Pagination{})
	assert.Nil(t, err)
	assert.Len(t, msgs, 1)
	anyMatcher := func(arg interface{}) bool { return true }
	t.Run("PruneDisabled", func(t *testing.T) {
		pruneConfig := getConfigurableMockedPruneConfig(t, false)
		err := PruneMessages(context.Background(), dataAccessor, pruneConfig)
		assert.Nil(t, err)
		msgs, _, err = dataAccessor.GetMessageRepository().GetMessagesForChannel(channel.ChannelID, &data.Pagination{})
		assert.Nil(t, err)
		assert.Len(t, msgs, 1)
	})
	t.Run("JobQueryError", func(t *testing.T) {
		originalGetJobs := getJobsForMessages
		defer func() { getJobsForMessages = originalGetJobs }()
		getJobsForMessages = func(dataAccessor storage.DataAccessor, messageIDs []string) (map[string][]*data.DeliveryJob, error) {
			log.Info().Msgf("Getting MOCK jobs for %d messages", len(messageIDs))
			return nil, assert.AnError
		}
		err := PruneMessages(context.Background(), dataAccessor, getMockedPruneConfig(t))
		assert.Equal(t, assert.AnError, err)
		msgs, _, err = dataAccessor.GetMessageRepository().GetMessagesForChannel(channel.ChannelID, &data.Pagination{})
		assert.Nil(t, err)
		assert.Len(t, msgs, 1)
	})
	t.Run("MessageDeleteError", func(t *testing.T) {
		messageIDMatcher := func(msgs []*data.Message) func(interface{}) bool {
			expectedIDs := make(map[string]bool)
			for _, msg := range msgs {
				expectedIDs[msg.ID.String()] = true
			}
			return func(arg interface{}) bool {
				ids, ok := arg.([]string)
				if !ok {
					return false
				}
				if len(ids) != len(msgs) {
					return false
				}
				for _, id := range ids {
					if _, found := expectedIDs[id]; !found {
						return false
					}
				}
				return true
			}
		}
		mockedMsgRepo := new(storagemocks.MessageRepository)
		mockedMsgRepo.On("DeleteMessagesAndJobs", mock.MatchedBy(anyMatcher), mock.MatchedBy(messageIDMatcher(msgs))).Return(assert.AnError)
		mockedMsgRepo.On("GetPrunableMessages", mock.Anything, mock.Anything, (*data.Cursor)(nil), 1000).Return(msgs, &data.Cursor{ID: "c1"}, nil).Once()
		mockedMsgRepo.On("GetPrunableMessages", mock.Anything, mock.Anything, mock.Anything, 1000).Return([]*data.Message{}, nil, nil).Once()
		mockDataAccessor := createMockDataAccessorWrapper(dataAccessor, mockedMsgRepo, nil)
		err = PruneMessages(context.Background(), mockDataAccessor, getMockedPruneConfig(t))
		assert.ErrorIs(t, err, assert.AnError)
		mockedMsgRepo.AssertExpectations(t)
	})
	t.Run("ArchiveError", func(t *testing.T) {
		originalArchiveMsg := archiveMessage
		defer func() { archiveMessage = originalArchiveMsg }()
		archiveMessage = func(message *data.Message, jobs []*data.DeliveryJob, archiveDirector *ArchiveDirector) error {
			log.Info().Msgf("Archiving MOCK message %s", message.ID)
			return assert.AnError
		}
		err := PruneMessages(context.Background(), dataAccessor, getMockedPruneConfig(t))
		assert.ErrorIs(t, err, assert.AnError)
		msgs, _, err = dataAccessor.GetMessageRepository().GetMessagesForChannel(channel.ChannelID, &data.Pagination{})
		assert.Nil(t, err)
		assert.Len(t, msgs, 1)
	})
	PruneMessages(context.Background(), dataAccessor, getMockedPruneConfig(t))
	msgs, _, err = dataAccessor.GetMessageRepository().GetMessagesForChannel(channel.ChannelID, &data.Pagination{})
	assert.Nil(t, err)
	assert.Len(t, msgs, 0)
}

func TestArchiveObjectNamesAreRunUnique(t *testing.T) {
	pruneConfig := getMockedPruneConfig(t)
	first, err := initArchiveDirector(pruneConfig)
	assert.Nil(t, err)
	defer first.Close()
	second, err := initArchiveDirector(pruneConfig)
	assert.Nil(t, err)
	defer second.Close()

	assert.NotEqual(t, first.LocalArchiveManager.objectName, second.LocalArchiveManager.objectName)
	assert.NotEqual(t, first.RemoteArchiveManager.objectName, second.RemoteArchiveManager.objectName)
	// Local and remote objects of one run share the same base name (and run ID).
	assert.Equal(t, "local_"+filepath.Base(first.RemoteArchiveManager.objectName), first.LocalArchiveManager.objectName)
}

func TestArchiveDirector_Close(t *testing.T) {
	t.Run("RemoteArchiveManagerNotNil", func(t *testing.T) {
		pruneConfig := getMockedPruneConfig(t)
		director, err := initArchiveDirector(pruneConfig)
		assert.Nil(t, err)
		director.Close()
	})
	t.Run("RemoteArchiveManagerNil", func(t *testing.T) {
		pruneConfig := getMockedPruneConfig(t)
		director, err := initArchiveDirector(pruneConfig)
		director.RemoteArchiveManager = nil
		assert.Nil(t, err)
		director.Close()
	})
}

// readArchivedSegments concatenates every committed segment in the unit-test export dir with the given prefix.
func readArchivedSegments(t *testing.T, prefix string) string {
	t.Helper()
	cwd, err := os.Getwd()
	assert.Nil(t, err)
	matches, err := filepath.Glob(filepath.Join(cwd, ".unit-test-data", prefix+"*_[0-9][0-9][0-9][0-9][0-9].jsonl"))
	assert.Nil(t, err)
	var builder strings.Builder
	for _, match := range matches {
		content, readErr := os.ReadFile(match)
		assert.Nil(t, readErr)
		builder.Write(content)
	}
	return builder.String()
}

func newUnsavedMessages(t *testing.T, count int) []*data.Message {
	t.Helper()
	producer, channel, _ := storage.SetupMessageDependencyFixture(dataAccessor.GetProducerRepository(), dataAccessor.GetChannelRepository(), dataAccessor.GetConsumerRepository(), "prune-run-consumer")
	msgs := make([]*data.Message, count)
	for i := range msgs {
		msg, err := data.NewMessage(channel, producer, `{"i":1}`, "application/json", data.HeadersMap{})
		assert.Nil(t, err)
		msgs[i] = msg
	}
	return msgs
}

func messageIDs(msgs []*data.Message) []string {
	ids := make([]string, len(msgs))
	for i, msg := range msgs {
		ids[i] = msg.ID.String()
	}
	return ids
}

func stubJobLookup(t *testing.T) {
	t.Helper()
	original := getJobsForMessages
	getJobsForMessages = func(storage.DataAccessor, []string) (map[string][]*data.DeliveryJob, error) {
		return map[string][]*data.DeliveryJob{}, nil
	}
	t.Cleanup(func() { getJobsForMessages = original })
}

func TestPruneRun(t *testing.T) {
	t.Run("FrozenCutoffAndCursorCarryOver", func(t *testing.T) {
		stubJobLookup(t)
		fixedNow := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
		originalNow := currentTime
		currentTime = func() time.Time { return fixedNow }
		defer func() { currentTime = originalNow }()
		expectedCutoff := fixedNow.Add(-retentionInDays * 24 * time.Hour)

		batchOne, batchTwo := newUnsavedMessages(t, 2), newUnsavedMessages(t, 1)
		cursorOne, cursorTwo := &data.Cursor{ID: "one"}, &data.Cursor{ID: "two"}
		msgRepo := new(storagemocks.MessageRepository)
		msgRepo.On("GetPrunableMessages", mock.Anything, expectedCutoff, (*data.Cursor)(nil), pruneBatchSize).Return(batchOne, cursorOne, nil).Once()
		msgRepo.On("GetPrunableMessages", mock.Anything, expectedCutoff, cursorOne, pruneBatchSize).Return(batchTwo, cursorTwo, nil).Once()
		msgRepo.On("GetPrunableMessages", mock.Anything, expectedCutoff, cursorTwo, pruneBatchSize).Return([]*data.Message{}, nil, nil).Once()
		msgRepo.On("DeleteMessagesAndJobs", mock.Anything, append(messageIDs(batchOne), messageIDs(batchTwo)...)).Return(nil).Once()

		err := PruneMessages(context.Background(), createMockDataAccessorWrapper(dataAccessor, msgRepo, nil), getMockedPruneConfig(t))
		assert.Nil(t, err)
		msgRepo.AssertExpectations(t)
	})

	t.Run("CommitsWhenUncommittedThresholdReached", func(t *testing.T) {
		stubJobLookup(t)
		originalMax := maxUncommittedMessages
		maxUncommittedMessages = 2
		defer func() { maxUncommittedMessages = originalMax }()

		batchOne, batchTwo := newUnsavedMessages(t, 2), newUnsavedMessages(t, 1)
		msgRepo := new(storagemocks.MessageRepository)
		msgRepo.On("GetPrunableMessages", mock.Anything, mock.Anything, (*data.Cursor)(nil), pruneBatchSize).Return(batchOne, &data.Cursor{ID: "one"}, nil).Once()
		msgRepo.On("GetPrunableMessages", mock.Anything, mock.Anything, &data.Cursor{ID: "one"}, pruneBatchSize).Return(batchTwo, &data.Cursor{ID: "two"}, nil).Once()
		msgRepo.On("GetPrunableMessages", mock.Anything, mock.Anything, &data.Cursor{ID: "two"}, pruneBatchSize).Return([]*data.Message{}, nil, nil).Once()
		msgRepo.On("DeleteMessagesAndJobs", mock.Anything, messageIDs(batchOne)).Return(nil).Once()
		msgRepo.On("DeleteMessagesAndJobs", mock.Anything, messageIDs(batchTwo)).Return(nil).Once()

		err := PruneMessages(context.Background(), createMockDataAccessorWrapper(dataAccessor, msgRepo, nil), getMockedPruneConfig(t))
		assert.Nil(t, err)
		msgRepo.AssertExpectations(t)
	})

	t.Run("BudgetExhaustedCommitsArchivedWorkAndSucceeds", func(t *testing.T) {
		stubJobLookup(t)
		pruneConfig := buildMockedPruneConfig(t, true, 50*time.Millisecond)

		batch := newUnsavedMessages(t, 3)
		msgRepo := new(storagemocks.MessageRepository)
		msgRepo.On("GetPrunableMessages", mock.Anything, mock.Anything, (*data.Cursor)(nil), pruneBatchSize).Return(batch, &data.Cursor{ID: "one"}, nil).Once()
		// Simulates the slow scan: blocks until the run budget cancels the query.
		msgRepo.On("GetPrunableMessages", mock.Anything, mock.Anything, &data.Cursor{ID: "one"}, pruneBatchSize).
			Return(func(ctx context.Context, _ time.Time, _ *data.Cursor, _ int) ([]*data.Message, *data.Cursor, error) {
				<-ctx.Done()
				return nil, nil, ctx.Err()
			}).Once()
		msgRepo.On("DeleteMessagesAndJobs", mock.Anything, messageIDs(batch)).Return(nil).Once()

		err := PruneMessages(context.Background(), createMockDataAccessorWrapper(dataAccessor, msgRepo, nil), pruneConfig)
		assert.Nil(t, err)
		msgRepo.AssertExpectations(t)
	})

	t.Run("CancelledBeforeStartDeletesNothing", func(t *testing.T) {
		msgRepo := new(storagemocks.MessageRepository)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := PruneMessages(ctx, createMockDataAccessorWrapper(dataAccessor, msgRepo, nil), getMockedPruneConfig(t))
		assert.Nil(t, err)
		msgRepo.AssertNotCalled(t, "GetPrunableMessages", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		msgRepo.AssertNotCalled(t, "DeleteMessagesAndJobs", mock.Anything, mock.Anything)
	})

	t.Run("ArchiveCommitFailureDeletesNothing", func(t *testing.T) {
		stubJobLookup(t)
		originalInit := initArchiveDirector
		initArchiveDirector = func(config.MessagePruningConfig) (*ArchiveDirector, error) {
			local, err := NewArchiveWriteManager(errorBucket{Bucket: NewBlobBucket(memblob.OpenBucket(nil)), errOnClose: true}, "local.jsonl", 1<<20)
			return &ArchiveDirector{LocalArchiveManager: local}, err
		}
		defer func() { initArchiveDirector = originalInit }()

		batch := newUnsavedMessages(t, 2)
		msgRepo := new(storagemocks.MessageRepository)
		msgRepo.On("GetPrunableMessages", mock.Anything, mock.Anything, (*data.Cursor)(nil), pruneBatchSize).Return(batch, &data.Cursor{ID: "one"}, nil).Once()
		msgRepo.On("GetPrunableMessages", mock.Anything, mock.Anything, mock.Anything, pruneBatchSize).Return([]*data.Message{}, nil, nil).Once()

		err := PruneMessages(context.Background(), createMockDataAccessorWrapper(dataAccessor, msgRepo, nil), getMockedPruneConfig(t))
		assert.ErrorContains(t, err, "archive commit failed")
		msgRepo.AssertNotCalled(t, "DeleteMessagesAndJobs", mock.Anything, mock.Anything)
	})

	t.Run("FailedDeleteChunkIsSkippedAndRunContinues", func(t *testing.T) {
		stubJobLookup(t)
		originalMax, originalChunk := maxUncommittedMessages, deleteChunkSize
		maxUncommittedMessages, deleteChunkSize = 2, 1
		defer func() { maxUncommittedMessages, deleteChunkSize = originalMax, originalChunk }()

		batchOne, batchTwo := newUnsavedMessages(t, 2), newUnsavedMessages(t, 1)
		msgRepo := new(storagemocks.MessageRepository)
		msgRepo.On("GetPrunableMessages", mock.Anything, mock.Anything, (*data.Cursor)(nil), pruneBatchSize).Return(batchOne, &data.Cursor{ID: "one"}, nil).Once()
		msgRepo.On("GetPrunableMessages", mock.Anything, mock.Anything, &data.Cursor{ID: "one"}, pruneBatchSize).Return(batchTwo, &data.Cursor{ID: "two"}, nil).Once()
		msgRepo.On("GetPrunableMessages", mock.Anything, mock.Anything, &data.Cursor{ID: "two"}, pruneBatchSize).Return([]*data.Message{}, nil, nil).Once()
		msgRepo.On("DeleteMessagesAndJobs", mock.Anything, messageIDs(batchOne)[:1]).Return(nil).Once()
		msgRepo.On("DeleteMessagesAndJobs", mock.Anything, messageIDs(batchOne)[1:]).Return(assert.AnError).Once()
		msgRepo.On("DeleteMessagesAndJobs", mock.Anything, messageIDs(batchTwo)).Return(nil).Once()

		err := PruneMessages(context.Background(), createMockDataAccessorWrapper(dataAccessor, msgRepo, nil), getMockedPruneConfig(t))
		assert.ErrorIs(t, err, assert.AnError)
		assert.ErrorContains(t, err, "failed to delete 1 archived messages in 1 chunk(s)")
		msgRepo.AssertExpectations(t)
	})

	t.Run("FetchErrorStillCommitsAndDeletesArchivedWork", func(t *testing.T) {
		stubJobLookup(t)
		batch := newUnsavedMessages(t, 2)
		msgRepo := new(storagemocks.MessageRepository)
		msgRepo.On("GetPrunableMessages", mock.Anything, mock.Anything, (*data.Cursor)(nil), pruneBatchSize).Return(batch, &data.Cursor{ID: "one"}, nil).Once()
		msgRepo.On("GetPrunableMessages", mock.Anything, mock.Anything, mock.Anything, pruneBatchSize).Return(nil, nil, assert.AnError).Once()
		msgRepo.On("DeleteMessagesAndJobs", mock.Anything, messageIDs(batch)).Return(nil).Once()

		err := PruneMessages(context.Background(), createMockDataAccessorWrapper(dataAccessor, msgRepo, nil), getMockedPruneConfig(t))
		assert.ErrorIs(t, err, assert.AnError)
		assert.ErrorContains(t, err, "failed to load messages to prune")
		msgRepo.AssertExpectations(t)
	})
}
