package controllers

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/julienschmidt/httprouter"
	"github.com/newscred/webhook-broker/dispatcher"
	"github.com/newscred/webhook-broker/storage"
	"github.com/rs/zerolog/hlog"
)

const (
	consumerPurgePath = consumerPath + "/purge"
)

var (
	errPurgeRequiresPause = errors.New("consumer must be dispatch-paused before its jobs can be purged; PUT .../dispatch-pause first")
)

// ConsumerPurgeController handles POST /channel/:channelId/consumer/:consumerId/purge
type ConsumerPurgeController struct {
	ChannelRepo     storage.ChannelRepository
	ConsumerRepo    storage.ConsumerRepository
	PauseRepo       storage.DispatchPauseRepository
	DeliveryJobRepo storage.DeliveryJobRepository
	DLQSummaryRepo  storage.DLQSummaryRepository
	Metrics         *dispatcher.MetricsContainer
	AdminAuth       *AdminAuth
}

// NewConsumerPurgeController creates a new consumer purge controller
func NewConsumerPurgeController(channelRepo storage.ChannelRepository, consumerRepo storage.ConsumerRepository, pauseRepo storage.DispatchPauseRepository,
	deliveryJobRepo storage.DeliveryJobRepository, dlqSummaryRepo storage.DLQSummaryRepository, metrics *dispatcher.MetricsContainer, adminAuth *AdminAuth) *ConsumerPurgeController {
	return &ConsumerPurgeController{ChannelRepo: channelRepo, ConsumerRepo: consumerRepo, PauseRepo: pauseRepo, DeliveryJobRepo: deliveryJobRepo,
		DLQSummaryRepo: dlqSummaryRepo, Metrics: metrics, AdminAuth: adminAuth}
}

// GetPath returns the endpoint's path
func (controller *ConsumerPurgeController) GetPath() string {
	return consumerPurgePath
}

// FormatAsRelativeLink formats this controller's URL
func (controller *ConsumerPurgeController) FormatAsRelativeLink(params ...httprouter.Param) string {
	return formatURL(params, consumerPurgePath, channelIDPathParamKey, consumerIDPathParamKey)
}

// Post deletes every job of the consumer (queued, inflight, delivered, dead and parked) so the consumer can then be
// deleted. The consumer itself must be dispatch-paused, which keeps the purge deliberate and stops hand-out while it
// runs. Returns {"deletedCount": N}; if the request is interrupted, the committed batches stay deleted and calling it
// again continues from there.
func (controller *ConsumerPurgeController) Post(w http.ResponseWriter, r *http.Request, params httprouter.Params) {
	if !controller.AdminAuth.Allow(w, r) {
		return
	}
	consumer, valid := getChannelConsumerWithAuth(w, r, params, controller.ChannelRepo, controller.ConsumerRepo)
	if !valid {
		return
	}
	if _, err := controller.PauseRepo.Get(consumer.ID.String()); err == sql.ErrNoRows {
		writeStatus(w, http.StatusConflict, errPurgeRequiresPause)
		return
	} else if err != nil {
		writeErr(w, err)
		return
	}

	deletedCount, deadCount, err := controller.DeliveryJobRepo.PurgeJobsForConsumer(consumer)
	if deadCount > 0 {
		controller.DLQSummaryRepo.DecrementCount(consumer.ID.String(), deadCount)
		controller.Metrics.DeadJobCount.WithLabelValues(consumer.ConsumingFrom.ChannelID, consumer.ID.String()).Sub(float64(deadCount))
	}
	logger := hlog.FromRequest(r)
	if err != nil {
		logger.Error().Err(err).Str("channelId", consumer.GetChannelIDSafely()).Str("consumerId", consumer.ConsumerID).Int64("deletedCount", deletedCount).
			Msg("consumer job purge failed part way; committed batches stay deleted")
		writeErr(w, err)
		return
	}
	logger.Info().Str("channelId", consumer.GetChannelIDSafely()).Str("consumerId", consumer.ConsumerID).Int64("deletedCount", deletedCount).
		Int64("deadCount", deadCount).Msg("consumer jobs purged")
	writeJSON(w, map[string]int64{"deletedCount": deletedCount})
}

// Generated with assistance from Claude AI
