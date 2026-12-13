package config

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
)

// main.go JSON-encodes the whole Config and writes it to the log at startup
// ("Configuration in Use : ..."). Every secret-bearing field must therefore be
// tagged json:"-". These tests fail if someone adds the secret back.

func TestConfigSecretsNeverSerialized(t *testing.T) {
	config := &Config{
		DBConnectionURL:         "user:db-password-secret@tcp(127.0.0.1:3306)/webhook-broker",
		HMACSharedSecret:        "hmac-shared-secret-value",
		DispatchPauseAdminToken: "dispatch-pause-token-value",
		SeedData: SeedData{
			DataHash: "seed-data-hash",
			Producers: []SeedProducer{
				{ID: "producer-id", Name: "producer-name", Token: "producer-token-secret"},
			},
			Channels: []SeedChannel{
				{ID: "channel-id", Name: "channel-name", Token: "channel-token-secret"},
			},
			Consumers: []SeedConsumer{
				{
					SeedProducer: SeedProducer{ID: "consumer-id", Name: "consumer-name", Token: "consumer-token-secret"},
					Channel:      "channel-id",
					Type:         PushConsumerStr,
				},
			},
		},
	}

	encoded, err := json.Marshal(config)
	assert.NoError(t, err)

	for _, secret := range []string{
		"db-password-secret",
		"hmac-shared-secret-value",
		"dispatch-pause-token-value",
		"producer-token-secret",
		"channel-token-secret",
		"consumer-token-secret",
	} {
		assert.NotContains(t, string(encoded), secret, "the config is logged at startup; %s must not be in it", secret)
	}
}

func TestConfigNonSecretsStillSerialized(t *testing.T) {
	config := &Config{
		HTTPListeningAddr: ":8080",
		GatewayAuthMode:   "hmac",
		LogFilename:       "/var/log/webhook-broker.log",
	}

	encoded, err := json.Marshal(config)
	assert.NoError(t, err)

	// Redaction must stay limited to the secrets: the startup dump is still
	// the operational record of what the broker booted with.
	assert.Contains(t, string(encoded), ":8080")
	assert.Contains(t, string(encoded), "hmac")
	assert.Contains(t, string(encoded), "/var/log/webhook-broker.log")
}

// Tagging the SeedData *field* on Config must not change how the SeedData
// *type* is serialized: SeedData.Value() writes it to the DB and
// config.go hashes it, and both must keep the tokens.
func TestSeedDataValueStillCarriesTokens(t *testing.T) {
	seedData := SeedData{
		Producers: []SeedProducer{{ID: "producer-id", Name: "producer-name", Token: "producer-token-secret"}},
	}

	value, err := seedData.Value()
	assert.NoError(t, err)
	assert.Contains(t, string(value.([]byte)), "producer-token-secret", "SeedData persisted to the DB must keep its tokens")
}

func TestLogSafeCopyMasksRetriggerEndpointCredentials(t *testing.T) {
	config := &Config{RetriggerBaseEndpoint: "http://user:retrigger-pass-secret@lb.example.com/"}

	encoded, err := json.Marshal(config.LogSafeCopy())
	assert.NoError(t, err)
	assert.NotContains(t, string(encoded), "retrigger-pass-secret")
	assert.Contains(t, string(encoded), "lb.example.com")
	assert.Contains(t, config.RetriggerBaseEndpoint, "retrigger-pass-secret", "original config must be untouched")

	bad := &Config{RetriggerBaseEndpoint: "http://user:bad-pass-secret@lb:notaport/"}
	encoded, err = json.Marshal(bad.LogSafeCopy())
	assert.NoError(t, err)
	assert.NotContains(t, string(encoded), "bad-pass-secret")
}

// Every Config field that is serialized into the startup log must be on this
// allowlist, so adding a field forces a decision on whether it can hold a secret.
func TestConfigSerializedFieldsAreAllowlisted(t *testing.T) {
	allowed := map[string]bool{}
	for _, name := range []string{
		"DBDialect", "DBConnectionMaxIdleTime", "DBConnectionMaxLifetime", "DBMaxIdleConnections", "DBMaxOpenConnections",
		"HTTPListeningAddr", "HTTPReadTimeout", "HTTPWriteTimeout",
		"LogFilename", "MaxFileSize", "MaxBackups", "MaxAge", "CompressBackupsEnabled",
		"TokenRequestHeaderName", "UserAgent", "ConnectionTimeout", "MaxMessageQueueSize", "MaxWorkers",
		"PriorityDispatcherEnabled", "RecoveryWorkersEnabled", "RetriggerBaseEndpoint", "MaxRetry", "RationalDelay",
		"RetryBackoffDelays", "LogLevel", "ExportPath", "ExportNodeName", "MessageRetentionDays",
		"RemoteExportDestination", "RemoteExportURL", "RemoteFilePrefix", "MaxArchiveFileSizeInMB", "MaxPruneRunDuration",
		"SchedulerIntervalMs", "MinScheduleDelayMinutes", "SchedulerBatchSize",
		"DLQSummaryUpdateIntervalSeconds", "GatewayAuthMode",
		"DefaultConsumerMaxConcurrency", "ConsumerMaxConcurrencyOverrides", "HMACTimestampToleranceSeconds", "AuthExemptPaths",
		"RegistryRefreshIntervalSeconds", "DrainIntervalSeconds", "DrainPageSize", "HandoffMode", "HandoffLeaseSeconds",
		"HandoffTimeoutSeconds", "HandoffMaxAttempts", "HandoffConcurrency", "HandoffHighWaterMark", "HandoffLocalFallbackDisabled",
	} {
		allowed[name] = true
	}
	typ := reflect.TypeOf(Config{})
	for name := range allowed {
		_, exists := typ.FieldByName(name)
		assert.True(t, exists, "allowlist entry %s is not a Config field; remove it", name)
	}
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if field.Tag.Get("json") == "-" || !field.IsExported() {
			continue
		}
		assert.True(t, allowed[field.Name], "Config.%s is serialized into the startup log: confirm it holds no secret, then add it to the allowlist (or tag it json:\"-\")", field.Name)
	}
}

// Generated with assistance from Claude AI
