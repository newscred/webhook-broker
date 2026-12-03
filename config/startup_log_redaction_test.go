package config

import (
	"encoding/json"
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

// Generated with assistance from Claude AI
