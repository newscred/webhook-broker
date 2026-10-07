package storage

import (
	"database/sql"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/newscred/webhook-broker/storage/data"
	"github.com/stretchr/testify/assert"
)

func newPurgeTestConsumer(t *testing.T, consumerID string) *data.Consumer {
	t.Helper()
	consumer, err := data.NewConsumer(channel1, consumerID, successfulGetTestToken, callbackURL, data.PullConsumerStr)
	assert.Nil(t, err)
	consumer, err = getConsumerRepo().Store(consumer)
	assert.Nil(t, err)
	t.Cleanup(func() { purgeAndDeleteConsumer(t, consumer) })
	return consumer
}

// purgeAndDeleteConsumer removes a test consumer and its jobs so they do not skew package-wide job counts that
// TestGetJobStatusCountsGroupedByConsumer asserts on
func purgeAndDeleteConsumer(t *testing.T, consumer *data.Consumer) {
	t.Helper()
	_, _, err := getDeliverJobRepository().PurgeJobsForConsumer(consumer)
	assert.Nil(t, err)
	if err = getConsumerRepo().Delete(consumer); err != nil {
		assert.ErrorIs(t, err, ErrNoRowsUpdated, "only an already-deleted consumer may fail to delete")
	}
}

func newDispatchedJob(t *testing.T, consumers ...*data.Consumer) (*data.Message, []*data.DeliveryJob) {
	t.Helper()
	msg := getMessageForJob()
	assert.Nil(t, getMessageRepository().Create(msg))
	jobs := make([]*data.DeliveryJob, 0, len(consumers))
	for _, consumer := range consumers {
		job, err := data.NewDeliveryJob(msg, consumer)
		assert.Nil(t, err)
		jobs = append(jobs, job)
	}
	assert.Nil(t, getDeliverJobRepository().DispatchMessage(msg, jobs...))
	return msg, jobs
}

func newParkedJob(t *testing.T, consumer *data.Consumer) *data.DeliveryJob {
	t.Helper()
	msg := getMessageForJob()
	assert.Nil(t, getMessageRepository().Create(msg))
	job, err := data.NewDeliveryJob(msg, consumer)
	assert.Nil(t, err)
	assert.Nil(t, getDeliverJobRepository().DispatchMessageWithParking(msg, nil, []*data.DeliveryJob{job}))
	return job
}

func TestPurgeJobsForConsumer(t *testing.T) {
	t.Run("AllStatusesAndParked", func(t *testing.T) {
		t.Parallel()
		djRepo := getDeliverJobRepository()
		consumer := newPurgeTestConsumer(t, "purge-all-statuses")
		bystander := newPurgeTestConsumer(t, "purge-all-statuses-bystander")

		queuedMsg, queuedJobs := newDispatchedJob(t, consumer, bystander)
		_, deliveredJobs := newDispatchedJob(t, consumer)
		assert.Nil(t, djRepo.MarkJobInflight(deliveredJobs[0]))
		assert.Nil(t, djRepo.MarkJobDelivered(deliveredJobs[0]))
		_, deadJobs := newDispatchedJob(t, consumer)
		assert.Nil(t, djRepo.MarkJobInflight(deadJobs[0]))
		assert.Nil(t, djRepo.MarkJobDead(deadJobs[0]))
		// Hand-out refuses paused consumers, so put jobs in their states first, then pause and park
		pauseConsumerForTest(t, consumer)
		parkedJob := newParkedJob(t, consumer)

		deletedCount, deadCount, err := djRepo.PurgeJobsForConsumer(consumer)

		assert.Nil(t, err)
		assert.Equal(t, int64(4), deletedCount)
		assert.Equal(t, int64(1), deadCount)
		for _, job := range []*data.DeliveryJob{queuedJobs[0], deliveredJobs[0], deadJobs[0]} {
			_, err = djRepo.GetByID(job.ID.String())
			assert.Equal(t, sql.ErrNoRows, err)
		}
		_, err = getJobParkingRepository().GetByID(parkedJob.ID.String())
		assert.Equal(t, sql.ErrNoRows, err)
		assert.Equal(t, 0, parkedCountFor(t, consumer))
		_, err = djRepo.GetByID(queuedJobs[1].ID.String())
		assert.Nil(t, err, "another consumer's job on the same message must survive")
		_, err = getMessageRepository().GetByID(queuedMsg.ID.String())
		assert.Nil(t, err, "messages are left for the pruner")

		assert.Nil(t, getConsumerRepo().Delete(consumer))
		_, err = NewDispatchPauseRepository(testDB).Get(consumer.ID.String())
		assert.Equal(t, sql.ErrNoRows, err, "the pause row cascades with the consumer")
	})

	t.Run("NoJobs", func(t *testing.T) {
		t.Parallel()
		consumer := newPurgeTestConsumer(t, "purge-no-jobs")

		deletedCount, deadCount, err := getDeliverJobRepository().PurgeJobsForConsumer(consumer)

		assert.Nil(t, err)
		assert.Equal(t, int64(0), deletedCount)
		assert.Equal(t, int64(0), deadCount)
	})
}

func TestPurgeJobsForConsumerInBatches(t *testing.T) {
	originalBatchSize := purgeJobsBatchSize
	purgeJobsBatchSize = 1
	defer func() { purgeJobsBatchSize = originalBatchSize }()
	djRepo := getDeliverJobRepository()
	consumer := newPurgeTestConsumer(t, "purge-in-batches")
	for i := 0; i < 3; i++ {
		newDispatchedJob(t, consumer)
	}
	pauseConsumerForTest(t, consumer)
	for i := 0; i < 2; i++ {
		newParkedJob(t, consumer)
	}

	deletedCount, deadCount, err := djRepo.PurgeJobsForConsumer(consumer)

	assert.Nil(t, err)
	assert.Equal(t, int64(5), deletedCount)
	assert.Equal(t, int64(0), deadCount)
	assert.Equal(t, 0, parkedCountFor(t, consumer))
	assert.Nil(t, getConsumerRepo().Delete(consumer))
}

func TestNormalizeConsumerDeleteFKError(t *testing.T) {
	assert.Equal(t, ErrConsumerHasJobs, normalizeDBError(&mysql.MySQLError{Number: 1451}, consumerDeleteErrorMap))
	assert.NotEqual(t, ErrConsumerHasJobs, normalizeDBError(&mysql.MySQLError{Number: 1062}, consumerDeleteErrorMap))
}

// Generated with assistance from Claude AI
