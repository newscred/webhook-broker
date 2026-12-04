package main

// Integration scenario for admin-token enforcement: with [dispatch-pause] admin-token and
// admin-token-required-for-management=true (as in every integration-test broker config), channel/producer/consumer
// management, consumer delete and purge, and DLQ deletes need X-Broker-Admin-Token, and GET responses carry no tokens
// without it. Exit codes 160-169 are reserved for this scenario.

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// adminTokenTransport adds the admin token to every request, as an operator or configuration management would. The
// shared test client uses it; testAdminTokenEnforcement uses a plain client to act as an unprivileged caller.
type adminTokenTransport struct {
	base http.RoundTripper
}

func (transport *adminTokenTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set(adminTokenHeader, itestAdminToken)
	return transport.base.RoundTrip(req)
}

func unprivilegedRequest(method, requestURL, body string, headers map[string]string) (int, []byte) {
	plainClient := &http.Client{Timeout: 5 * time.Second}
	req, _ := http.NewRequest(method, requestURL, strings.NewReader(body))
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := plainClient.Do(req)
	exitIf(err != nil, 160, "request %s %s failed: %v", method, requestURL, err)
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, respBody
}

func tokenIn(body []byte) string {
	model := map[string]interface{}{}
	json.Unmarshal(body, &model)
	token, _ := model["Token"].(string)
	return token
}

func testAdminTokenEnforcement() {
	log.Println("Starting admin token enforcement")
	channelID, consumerID, producerID := "itest-admin-auth", "itest-admin-auth-c", "itest-admin-auth-p"
	pauseTestChannel(channelID)
	pauseTestConsumer(channelID, consumerID, "pull")
	formValues := url.Values{}
	formValues.Add(tokenFormParamKey, token)
	status, _, body := doRequest(http.MethodPut, brokerBaseURL+"/producer/"+producerID, formValues.Encode(), map[string]string{headerContentType: formDataContentTypeHeaderValue})
	exitIf(status != http.StatusOK, 160, "admin could not create producer: %d %s", status, string(body))

	// Reads: the admin sees tokens, an unprivileged caller gets them blanked
	for _, resource := range []string{"/channel/" + channelID, "/producer/" + producerID, "/channel/" + channelID + "/consumer/" + consumerID} {
		status, _, body = doRequest(http.MethodGet, brokerBaseURL+resource, "", nil)
		exitIf(status != http.StatusOK || tokenIn(body) != token, 161, "admin GET %s: %d, token %q", resource, status, tokenIn(body))
		status, body = unprivilegedRequest(http.MethodGet, brokerBaseURL+resource, "", nil)
		exitIf(status != http.StatusOK || tokenIn(body) != "", 161, "unprivileged GET %s: %d, token %q leaked", resource, status, tokenIn(body))
	}
	status, _ = unprivilegedRequest(http.MethodGet, brokerBaseURL+"/_status", "", nil)
	exitIf(status != http.StatusOK, 162, "/_status must stay open for health checks, got %d", status)

	// Management without the admin token is refused and changes nothing
	form := map[string]string{headerContentType: formDataContentTypeHeaderValue}
	status, _ = unprivilegedRequest(http.MethodPut, brokerBaseURL+"/channel/itest-admin-auth-new", formValues.Encode(), form)
	exitIf(status != http.StatusUnauthorized, 163, "unprivileged channel create returned %d, expected 401", status)
	status, _, _ = doRequest(http.MethodGet, brokerBaseURL+"/channel/itest-admin-auth-new", "", nil)
	exitIf(status != http.StatusNotFound, 163, "refused channel create still created the channel: %d", status)

	hijack := url.Values{}
	hijack.Add(tokenFormParamKey, "attacker-token")
	hijack.Add(callbackURLFormParamKey, "http://attacker.invalid/steal")
	hijack.Add(consumerTypeFormParamKey, "push")
	status, _ = unprivilegedRequest(http.MethodPut, brokerBaseURL+"/channel/"+channelID+"/consumer/itest-admin-auth-spy", hijack.Encode(), form)
	exitIf(status != http.StatusUnauthorized, 164, "unprivileged consumer create returned %d, expected 401", status)
	status, _, _ = doRequest(http.MethodGet, brokerBaseURL+"/channel/"+channelID+"/consumer/itest-admin-auth-spy", "", nil)
	exitIf(status != http.StatusNotFound, 164, "refused consumer create still created the consumer: %d", status)

	consumerURL := brokerBaseURL + "/channel/" + channelID + "/consumer/" + consumerID
	_, header, _ := doRequest(http.MethodGet, consumerURL, "", nil)
	status, _ = unprivilegedRequest(http.MethodDelete, consumerURL, "", map[string]string{headerUnmodifiedSince: header.Get(headerLastModified)})
	exitIf(status != http.StatusUnauthorized, 165, "unprivileged consumer delete returned %d, expected 401", status)
	status, _, _ = doRequest(http.MethodGet, consumerURL, "", nil)
	exitIf(status != http.StatusOK, 165, "refused delete removed the consumer: %d", status)

	// Destructive job endpoints need the admin token on top of the channel and consumer tokens
	stakeholderTokens := map[string]string{headerChannelToken: token, headerConsumerToken: token}
	for _, destructive := range []struct{ method, path string }{
		{http.MethodPost, "/purge"}, {http.MethodDelete, "/dlq"}, {http.MethodDelete, "/job/any-job"},
	} {
		status, _ = unprivilegedRequest(destructive.method, consumerURL+destructive.path, "", stakeholderTokens)
		exitIf(status != http.StatusUnauthorized, 166, "unprivileged %s %s returned %d, expected 401", destructive.method, destructive.path, status)
	}

	// Operational endpoints keep working with only the stakeholder tokens
	broadcastHeaders := map[string]string{headerChannelToken: token, headerProducerToken: token, headerProducerID: producerID, headerContentType: "application/json"}
	status, body = unprivilegedRequest(http.MethodPost, brokerBaseURL+"/channel/"+channelID+"/broadcast", `{"admin":"not needed"}`, broadcastHeaders)
	exitIf(status != http.StatusCreated, 167, "unprivileged broadcast returned %d %s, expected 201", status, string(body))
	exitIf(!waitFor(10*time.Second, func() bool {
		status, body = unprivilegedRequest(http.MethodGet, consumerURL+"/queued-jobs?limit=10", "", stakeholderTokens)
		result := JobListResult{}
		json.Unmarshal(body, &result)
		return status == http.StatusOK && len(result.Result) == 1
	}), 167, "pull consumer could not fetch its job without the admin token: %d %s", status, string(body))
	log.Println("Admin token enforcement test passed")
}

// Generated with assistance from Claude AI
