package controllers

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/newscred/webhook-broker/config"
	configmocks "github.com/newscred/webhook-broker/config/mocks"
	"github.com/newscred/webhook-broker/dispatcher"
	"github.com/newscred/webhook-broker/parking"
	"github.com/newscred/webhook-broker/storage/data"
	storagemocks "github.com/newscred/webhook-broker/storage/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

const adminAuthTestToken = "admin-auth-test-token"

func newEnforcedAdminAuth() *AdminAuth {
	adminConfig := new(configmocks.DispatchPauseConfig)
	adminConfig.On("IsAdminTokenRequiredForManagement").Return(true)
	adminConfig.On("GetAdminToken").Return(adminAuthTestToken)
	return NewAdminAuth(adminConfig)
}

func newOpenAdminAuth() *AdminAuth {
	adminConfig := new(configmocks.DispatchPauseConfig)
	adminConfig.On("IsAdminTokenRequiredForManagement").Return(false)
	adminConfig.On("GetAdminToken").Return("")
	return NewAdminAuth(adminConfig)
}

// newTokenOnlyAdminAuth has an admin token configured (e.g. for dispatch pause) without opting in to management
// enforcement; it must stay open even for requests that send the token
func newTokenOnlyAdminAuth() *AdminAuth {
	adminConfig := new(configmocks.DispatchPauseConfig)
	adminConfig.On("IsAdminTokenRequiredForManagement").Return(false)
	adminConfig.On("GetAdminToken").Return(adminAuthTestToken)
	return NewAdminAuth(adminConfig)
}

func adminRequest(method, target, adminToken string) *http.Request {
	req := httptest.NewRequest(method, target, nil)
	if adminToken != "" {
		req.Header.Set(parking.AdminTokenHeader, adminToken)
	}
	return req
}

// serveRecovering serves the request and reports a panic (a call into a repository mock with no expectations, i.e. the
// request got past the admin gate) as status -1, so each endpoint fails on its own instead of aborting the test
func serveRecovering(handler http.Handler, req *http.Request) (code int) {
	defer func() {
		if recover() != nil {
			code = -1
		}
	}()
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr.Code
}

func TestAdminAuth(t *testing.T) {
	cases := []struct {
		name          string
		auth          *AdminAuth
		adminToken    string
		expectAllowed bool
	}{
		{"NilIsOpen", nil, "", true},
		{"UnconfiguredIsOpen", newOpenAdminAuth(), "", true},
		{"TokenWithoutOptInIsOpen", newTokenOnlyAdminAuth(), "", true},
		{"EnforcedWithoutToken", newEnforcedAdminAuth(), "", false},
		{"EnforcedWithWrongToken", newEnforcedAdminAuth(), "wrong", false},
		{"EnforcedWithToken", newEnforcedAdminAuth(), adminAuthTestToken, true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			rr := httptest.NewRecorder()
			req := adminRequest(http.MethodGet, "/", testCase.adminToken)
			assert.Equal(t, testCase.expectAllowed, testCase.auth.Allow(rr, req))
			assert.Equal(t, testCase.expectAllowed, testCase.auth.CanSeeTokens(req))
			if !testCase.expectAllowed {
				assert.Equal(t, http.StatusUnauthorized, rr.Code)
			}
		})
	}
}

// TestAdminAuthGatesManagementEndpoints checks every gated endpoint refuses a request without the admin token before
// touching storage (the mocked repositories have no expectations, so any call would fail the request), and lets it
// past the gate with the token.
func TestAdminAuthGatesManagementEndpoints(t *testing.T) {
	channelURL := "/channel/" + dlqDeleteChannel.ChannelID
	consumerURL := channelURL + "/consumer/" + dlqDeleteConsumer.ConsumerID
	newChannelController := func(auth *AdminAuth) EndpointController {
		controller := getNewChannelController(new(storagemocks.ChannelRepository))
		controller.AdminAuth = auth
		return controller
	}
	newConsumerController := func(auth *AdminAuth) EndpointController {
		controller := getNewConsumerController(new(storagemocks.ConsumerRepository))
		controller.AdminAuth = auth
		return controller
	}
	metrics := dispatcher.NewMetricsContainer()
	endpoints := []struct {
		name       string
		method     string
		target     string
		controller func(auth *AdminAuth) EndpointController
	}{
		{"PutChannel", http.MethodPut, channelURL, newChannelController},
		{"PutProducer", http.MethodPut, "/producer/admin-auth-producer", func(auth *AdminAuth) EndpointController {
			return NewProducerController(new(storagemocks.ProducerRepository), auth)
		}},
		{"PutConsumer", http.MethodPut, consumerURL, newConsumerController},
		{"DeleteConsumer", http.MethodDelete, consumerURL, newConsumerController},
		{"PurgeConsumer", http.MethodPost, consumerURL + "/purge", func(auth *AdminAuth) EndpointController {
			return NewConsumerPurgeController(new(storagemocks.ChannelRepository), new(storagemocks.ConsumerRepository), nil, nil, nil, metrics, auth)
		}},
		{"PurgeDLQ", http.MethodDelete, consumerURL + "/dlq", func(auth *AdminAuth) EndpointController {
			return NewDLQPurgeController(new(storagemocks.ChannelRepository), new(storagemocks.ConsumerRepository), nil, nil, nil, metrics, auth)
		}},
		{"DeleteDeadJob", http.MethodDelete, consumerURL + "/job/some-job", func(auth *AdminAuth) EndpointController {
			return NewDeadJobDeleteController(new(storagemocks.ChannelRepository), new(storagemocks.ConsumerRepository), nil, nil, nil, metrics, auth)
		}},
	}
	for _, endpoint := range endpoints {
		t.Run(endpoint.name+"/WithoutToken", func(t *testing.T) {
			code := serveRecovering(createTestRouter(endpoint.controller(newEnforcedAdminAuth())), adminRequest(endpoint.method, endpoint.target, ""))
			assert.Equal(t, http.StatusUnauthorized, code, "-1 means the request reached storage")
		})
		t.Run(endpoint.name+"/WrongToken", func(t *testing.T) {
			code := serveRecovering(createTestRouter(endpoint.controller(newEnforcedAdminAuth())), adminRequest(endpoint.method, endpoint.target, "wrong"))
			assert.Equal(t, http.StatusUnauthorized, code, "-1 means the request reached storage")
		})
	}
}

func TestAdminAuthAllowsManagementWithToken(t *testing.T) {
	producerID := "admin-auth-producer"
	form := url.Values{"token": {"admin-auth-producer-token"}}
	newPut := func(adminToken string) *http.Request {
		req := httptest.NewRequest(http.MethodPut, "/producer/"+producerID, strings.NewReader(form.Encode()))
		req.Header.Set(headerContentType, formDataContentTypeHeaderValue)
		if adminToken != "" {
			req.Header.Set(parking.AdminTokenHeader, adminToken)
		}
		return req
	}
	mockProducerRepo := new(storagemocks.ProducerRepository)
	router := createTestRouter(NewProducerController(mockProducerRepo, newEnforcedAdminAuth()))

	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, newPut(""))
	assert.Equal(t, http.StatusUnauthorized, rr.Code)
	mockProducerRepo.AssertNotCalled(t, "Store", mock.Anything)

	stored, _ := data.NewProducer(producerID, "admin-auth-producer-token")
	mockProducerRepo.On("Get", producerID).Return(nil, sql.ErrNoRows)
	mockProducerRepo.On("Store", mock.AnythingOfType("*data.Producer")).Return(stored, nil)
	rr = httptest.NewRecorder()
	router.ServeHTTP(rr, newPut(adminAuthTestToken))
	assert.Equal(t, http.StatusOK, rr.Code)
	created := &MsgStakeholder{}
	assert.Nil(t, json.Unmarshal(rr.Body.Bytes(), created))
	assert.Equal(t, "admin-auth-producer-token", created.Token, "the admin who created it sees the token")
	mockProducerRepo.AssertExpectations(t)
}

func TestAdminAuthRedactsTokens(t *testing.T) {
	producer, _ := data.NewProducer("admin-auth-redact-producer", "admin-auth-redact-producer-token")
	mockProducerRepo := new(storagemocks.ProducerRepository)
	mockProducerRepo.On("Get", producer.ProducerID).Return(producer, nil)
	consumerController := getNewConsumerController(consumerRepo)
	channelController := getNewChannelController(channelRepo)
	producerController := NewProducerController(mockProducerRepo, nil)
	resources := []struct {
		name          string
		target        string
		expectedToken string
		setAuth       func(auth *AdminAuth)
		controller    EndpointController
	}{
		{"Channel", "/channel/" + dlqDeleteChannel.ChannelID, dlqDeleteChannel.Token, func(auth *AdminAuth) { channelController.AdminAuth = auth }, channelController},
		{"Producer", "/producer/" + producer.ProducerID, producer.Token, func(auth *AdminAuth) { producerController.AdminAuth = auth }, producerController},
		{"Consumer", "/channel/" + dlqDeleteChannel.ChannelID + "/consumer/" + dlqDeleteConsumer.ConsumerID, dlqDeleteConsumer.Token,
			func(auth *AdminAuth) { consumerController.AdminAuth = auth }, consumerController},
	}
	modes := []struct {
		name        string
		auth        *AdminAuth
		adminToken  string
		expectToken bool
	}{
		{"Open", newOpenAdminAuth(), "", true},
		{"TokenWithoutOptIn", newTokenOnlyAdminAuth(), "", true},
		{"EnforcedWithoutToken", newEnforcedAdminAuth(), "", false},
		{"EnforcedWithToken", newEnforcedAdminAuth(), adminAuthTestToken, true},
	}
	for _, resource := range resources {
		for _, mode := range modes {
			t.Run(resource.name+"/"+mode.name, func(t *testing.T) {
				resource.setAuth(mode.auth)
				rr := httptest.NewRecorder()
				createTestRouter(resource.controller).ServeHTTP(rr, adminRequest(http.MethodGet, resource.target, mode.adminToken))
				assert.Equal(t, http.StatusOK, rr.Code)
				body := map[string]interface{}{}
				assert.Nil(t, json.Unmarshal(rr.Body.Bytes(), &body))
				if mode.expectToken {
					assert.Equal(t, resource.expectedToken, body["Token"])
				} else {
					assert.Equal(t, "", body["Token"])
					assert.NotContains(t, rr.Body.String(), resource.expectedToken)
				}
			})
		}
	}
}

func TestAdminAuthRedactsSeedData(t *testing.T) {
	seed := &config.SeedData{
		DataHash:  "eyJ0b2tlbnMiOiJpbnNpZGUifQ==",
		Producers: []config.SeedProducer{{ID: "p", Token: "producer-secret"}},
		Channels:  []config.SeedChannel{{ID: "c", Token: "channel-secret"}},
		Consumers: []config.SeedConsumer{{SeedProducer: config.SeedProducer{ID: "k", Token: "consumer-secret"}, Channel: "c"}},
	}

	redacted := newEnforcedAdminAuth().redactSeedData(adminRequest(http.MethodGet, "/_status", ""), seed)
	assert.Empty(t, redacted.DataHash)
	assert.Equal(t, "p", redacted.Producers[0].ID)
	assert.Empty(t, redacted.Producers[0].Token)
	assert.Empty(t, redacted.Channels[0].Token)
	assert.Empty(t, redacted.Consumers[0].Token)
	assert.Equal(t, "c", redacted.Consumers[0].Channel)
	assert.Equal(t, "consumer-secret", seed.Consumers[0].Token, "the stored seed data must not be mutated")

	assert.Same(t, seed, newEnforcedAdminAuth().redactSeedData(adminRequest(http.MethodGet, "/_status", adminAuthTestToken), seed))
	assert.Same(t, seed, newOpenAdminAuth().redactSeedData(adminRequest(http.MethodGet, "/_status", ""), seed))
	assert.Nil(t, newEnforcedAdminAuth().redactSeedData(adminRequest(http.MethodGet, "/_status", ""), nil))
}

func TestStatusRedactsSeedTokens(t *testing.T) {
	mAppRepo := new(storagemocks.AppRepository)
	mAppRepo.On("GetApp").Return(defaultApp, nil)
	router := createTestRouter(NewStatusController(mAppRepo, newEnforcedAdminAuth()))
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, adminRequest(http.MethodGet, "/_status", ""))
	assert.Equal(t, http.StatusOK, rr.Code)
	for _, producer := range seedData.Producers {
		assert.NotContains(t, rr.Body.String(), `"Token":"`+producer.Token+`"`)
	}
	assert.NotContains(t, rr.Body.String(), seedData.DataHash)
}

// Generated with assistance from Claude AI
