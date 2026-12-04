package controllers

import (
	"net/http"

	"github.com/newscred/webhook-broker/config"
	"github.com/rs/zerolog/log"
)

// AdminAuth gates resource management (PUT channel, producer and consumer; DELETE consumer) and destructive job
// endpoints (consumer purge, DLQ purge, dead-job delete) behind the admin token ([dispatch-pause] admin-token), and
// decides whether responses may include channel, producer and consumer tokens.
//
// Enforcement is opt-in: it needs both admin-token and admin-token-required-for-management = true. The flag is separate
// so that setting the admin token for dispatch pause (global pause, HTTP hand-off) does not lock out management clients
// that do not send it yet. Until enforcement is on the broker stays open as it always was: every request is allowed and
// responses include tokens. A nil *AdminAuth behaves the same way.
type AdminAuth struct {
	config config.DispatchPauseConfig
}

// NewAdminAuth creates the admin gate; it logs a warning at startup when no admin token is configured
func NewAdminAuth(adminConfig config.DispatchPauseConfig) *AdminAuth {
	auth := &AdminAuth{config: adminConfig}
	if !auth.Enforced() {
		log.Warn().Msg("[dispatch-pause] admin-token-required-for-management is off: channel, producer and consumer management, consumer delete " +
			"and purge, and DLQ deletes are unauthenticated, and GET responses and /_status include tokens")
	}
	return auth
}

// Enforced returns true once admin-token-required-for-management is on (which needs an admin token)
func (auth *AdminAuth) Enforced() bool {
	return auth != nil && auth.config != nil && auth.config.IsAdminTokenRequiredForManagement()
}

// Allow returns true if the request may proceed: either enforcement is off or the request carries the admin token.
// Otherwise it writes 401 and returns false.
func (auth *AdminAuth) Allow(w http.ResponseWriter, r *http.Request) bool {
	if !auth.Enforced() || isAdminAuthorized(r, auth.config) {
		return true
	}
	writeStatus(w, http.StatusUnauthorized, errAdminTokenMismatch)
	return false
}

// CanSeeTokens returns true if responses to this request may include channel, producer and consumer tokens
func (auth *AdminAuth) CanSeeTokens(r *http.Request) bool {
	return !auth.Enforced() || isAdminAuthorized(r, auth.config)
}

func (auth *AdminAuth) redactStakeholder(r *http.Request, stakeholder *MsgStakeholder) {
	if !auth.CanSeeTokens(r) {
		stakeholder.Token = ""
	}
}

// redactSeedData returns seed data safe for the request. DataHash is cleared along with the tokens because it embeds
// the serialised seed data, tokens included.
func (auth *AdminAuth) redactSeedData(r *http.Request, seedData *config.SeedData) *config.SeedData {
	if seedData == nil || auth.CanSeeTokens(r) {
		return seedData
	}
	redacted := &config.SeedData{
		Producers: make([]config.SeedProducer, len(seedData.Producers)),
		Channels:  make([]config.SeedChannel, len(seedData.Channels)),
		Consumers: make([]config.SeedConsumer, len(seedData.Consumers)),
	}
	copy(redacted.Producers, seedData.Producers)
	copy(redacted.Channels, seedData.Channels)
	copy(redacted.Consumers, seedData.Consumers)
	for index := range redacted.Producers {
		redacted.Producers[index].Token = ""
	}
	for index := range redacted.Channels {
		redacted.Channels[index].Token = ""
	}
	for index := range redacted.Consumers {
		redacted.Consumers[index].Token = ""
	}
	return redacted
}

// Generated with assistance from Claude AI
