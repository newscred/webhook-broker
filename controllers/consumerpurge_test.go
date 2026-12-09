package controllers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/julienschmidt/httprouter"
	"github.com/newscred/webhook-broker/dispatcher"
	"github.com/newscred/webhook-broker/storage/data"
	storagemocks "github.com/newscred/webhook-broker/storage/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

func TestConsumerPurgeControllerGetPath(t *testing.T) {
	controller := NewConsumerPurgeController(nil, nil, nil, nil, nil, nil, nil)
	assert.Equal(t, "/channel/:channelId/consumer/:consumerId/purge", controller.GetPath())
	link := controller.FormatAsRelativeLink(
		httprouter.Param{Key: channelIDPathParamKey, Value: "ch1"},
		httprouter.Param{Key: consumerIDPathParamKey, Value: "c1"},
	)
	assert.Equal(t, "/channel/ch1/consumer/c1/purge", link)
}

func TestConsumerPurgePost(t *testing.T) {
	baseURL := "/channel/" + dlqDeleteChannel.ChannelID + "/consumer/" + dlqDeleteConsumer.ConsumerID + "/purge"
	newRequest := func(channelToken, consumerToken string) *http.Request {
		req, _ := http.NewRequest(http.MethodPost, baseURL, nil)
		req.Header.Set(headerChannelToken, channelToken)
		req.Header.Set(headerConsumerToken, consumerToken)
		return req
	}
	type mocks struct {
		pause   *storagemocks.DispatchPauseRepository
		djRepo  *storagemocks.DeliveryJobRepository
		summary *storagemocks.DLQSummaryRepository
	}
	setup := func() (*ConsumerPurgeController, mocks) {
		m := mocks{new(storagemocks.DispatchPauseRepository), new(storagemocks.DeliveryJobRepository), new(storagemocks.DLQSummaryRepository)}
		return NewConsumerPurgeController(channelRepo, consumerRepo, m.pause, m.djRepo, m.summary, dispatcher.NewMetricsContainer(), nil), m
	}
	paused := &data.DispatchPause{Scope: dlqDeleteConsumer.ID.String(), ConsumerID: dlqDeleteConsumer.ID.String()}

	t.Run("Success", func(t *testing.T) {
		t.Parallel()
		controller, m := setup()
		m.pause.On("Get", dlqDeleteConsumer.ID.String()).Return(paused, nil)
		m.djRepo.On("PurgeJobsForConsumer", mock.AnythingOfType("*data.Consumer")).Return(int64(7), int64(2), nil)
		m.summary.On("DecrementCount", dlqDeleteConsumer.ID.String(), int64(2)).Return(nil)
		rr := httptest.NewRecorder()
		createTestRouter(controller).ServeHTTP(rr, newRequest(dlqDeleteChannel.Token, dlqDeleteConsumer.Token))
		assert.Equal(t, http.StatusOK, rr.Code)
		var result map[string]int64
		assert.Nil(t, json.Unmarshal(rr.Body.Bytes(), &result))
		assert.Equal(t, int64(7), result["deletedCount"])
		m.djRepo.AssertExpectations(t)
		m.summary.AssertExpectations(t)
	})

	t.Run("NoDeadJobsLeavesDLQSummary", func(t *testing.T) {
		t.Parallel()
		controller, m := setup()
		m.pause.On("Get", dlqDeleteConsumer.ID.String()).Return(paused, nil)
		m.djRepo.On("PurgeJobsForConsumer", mock.AnythingOfType("*data.Consumer")).Return(int64(0), int64(0), nil)
		rr := httptest.NewRecorder()
		createTestRouter(controller).ServeHTTP(rr, newRequest(dlqDeleteChannel.Token, dlqDeleteConsumer.Token))
		assert.Equal(t, http.StatusOK, rr.Code)
		m.summary.AssertNotCalled(t, "DecrementCount", mock.Anything, mock.Anything)
	})

	t.Run("NotPausedIsConflict", func(t *testing.T) {
		t.Parallel()
		controller, m := setup()
		m.pause.On("Get", dlqDeleteConsumer.ID.String()).Return(nil, sql.ErrNoRows)
		rr := httptest.NewRecorder()
		createTestRouter(controller).ServeHTTP(rr, newRequest(dlqDeleteChannel.Token, dlqDeleteConsumer.Token))
		assert.Equal(t, http.StatusConflict, rr.Code)
		assert.Contains(t, rr.Body.String(), "dispatch-pause")
		m.djRepo.AssertNotCalled(t, "PurgeJobsForConsumer", mock.Anything)
	})

	t.Run("PauseLookupError", func(t *testing.T) {
		t.Parallel()
		controller, m := setup()
		m.pause.On("Get", dlqDeleteConsumer.ID.String()).Return(nil, errors.New("db down"))
		rr := httptest.NewRecorder()
		createTestRouter(controller).ServeHTTP(rr, newRequest(dlqDeleteChannel.Token, dlqDeleteConsumer.Token))
		assert.Equal(t, http.StatusInternalServerError, rr.Code)
		m.djRepo.AssertNotCalled(t, "PurgeJobsForConsumer", mock.Anything)
	})

	t.Run("PartialFailureStillDecrementsDeadCount", func(t *testing.T) {
		t.Parallel()
		controller, m := setup()
		m.pause.On("Get", dlqDeleteConsumer.ID.String()).Return(paused, nil)
		m.djRepo.On("PurgeJobsForConsumer", mock.AnythingOfType("*data.Consumer")).Return(int64(5000), int64(3), errors.New("lock wait timeout"))
		m.summary.On("DecrementCount", dlqDeleteConsumer.ID.String(), int64(3)).Return(nil)
		rr := httptest.NewRecorder()
		createTestRouter(controller).ServeHTTP(rr, newRequest(dlqDeleteChannel.Token, dlqDeleteConsumer.Token))
		assert.Equal(t, http.StatusInternalServerError, rr.Code)
		m.summary.AssertExpectations(t)
	})

	t.Run("WrongConsumerToken", func(t *testing.T) {
		t.Parallel()
		controller, m := setup()
		rr := httptest.NewRecorder()
		createTestRouter(controller).ServeHTTP(rr, newRequest(dlqDeleteChannel.Token, "wrong-token"))
		assert.Equal(t, http.StatusForbidden, rr.Code)
		m.pause.AssertNotCalled(t, "Get", mock.Anything)
		m.djRepo.AssertNotCalled(t, "PurgeJobsForConsumer", mock.Anything)
	})
}

// Generated with assistance from Claude AI
