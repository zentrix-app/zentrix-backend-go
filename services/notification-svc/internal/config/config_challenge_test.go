package config_test

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/config"
)

// Helper to isolate environment variables during config tests.
func withCleanEnv(t *testing.T, envs map[string]string, testFn func(t *testing.T)) {
	t.Helper()
	original := make(map[string]string)
	managedKeys := []string{
		"PORT", "APP_ENV", "LOG_LEVEL", "READ_BUFFER_SIZE",
		"KAFKA_BROKERS", "KAFKA_NOTIFICATION_TOPIC", "KAFKA_NOTIFICATION_GROUP",
		"WORKER_COUNT", "WORKER_QUEUE_SIZE",
		"REDIS_ENABLED", "REDIS_HOST", "REDIS_PORT", "REDIS_PASSWORD", "REDIS_DB",
		"IDEMPOTENCY_TTL", "IDEMPOTENCY_PREFIX",
		"EMAIL_PROVIDER", "FROM_EMAIL", "FROM_NAME",
		"SMTP_HOST", "SMTP_PORT", "SMTP_USER", "SMTP_PASSWORD", "MAILJET_API_KEY", "MAILJET_SECRET_KEY",
		"TELEGRAM_BOT_TOKEN", "TELEGRAM_ADMIN_CHAT_ID",
		"worker_count", "worker_queue_size", "redis_enabled", "idempotency_ttl",
	}

	for _, k := range managedKeys {
		if val, exists := os.LookupEnv(k); exists {
			original[k] = val
		}
		os.Unsetenv(k)
	}

	for k, v := range envs {
		os.Setenv(k, v)
	}

	defer func() {
		for _, k := range managedKeys {
			os.Unsetenv(k)
		}
		for k, v := range original {
			os.Setenv(k, v)
		}
	}()

	testFn(t)
}

// ============================================================================
// 1. WORKER_COUNT Extreme & Invalid Variations
// ============================================================================

func TestChallenge_WorkerCount_ExtremeAndInvalid(t *testing.T) {
	cases := []struct {
		name          string
		envValue      string
		expectedCount int
	}{
		{"empty string", "", 5},
		{"valid positive int", "8", 8},
		{"valid single worker", "1", 1},
		{"zero", "0", 5},
		{"negative one", "-1", 5},
		{"negative large", "-100", 5},
		{"float string", "5.5", 5},
		{"string words", "ten", 5},
		{"boolean string", "true", 5},
		{"null literal", "null", 5},
		{"whitespace only", "   ", 5},
		{"hexadecimal string", "0x0A", 5},
		{"integer overflow string", "99999999999999999999999", 5},
		{"large safe positive", "50", 50},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withCleanEnv(t, map[string]string{"WORKER_COUNT": tc.envValue}, func(t *testing.T) {
				cfg := config.LoadConfig()
				require.NotNil(t, cfg)
				assert.Equal(t, tc.expectedCount, cfg.Worker.WorkerCount,
					"WORKER_COUNT=%q should result in WorkerCount=%d", tc.envValue, tc.expectedCount)
			})
		})
	}
}

// ============================================================================
// 2. WORKER_QUEUE_SIZE Extreme & Invalid Variations
// ============================================================================

func TestChallenge_WorkerQueueSize_ExtremeAndInvalid(t *testing.T) {
	cases := []struct {
		name         string
		envValue     string
		expectedSize int
	}{
		{"empty string", "", 100},
		{"valid positive int", "500", 500},
		{"zero", "0", 100},
		{"negative number", "-50", 100},
		{"non-numeric string", "unlimited", 100},
		{"float string", "100.5", 100},
		{"integer overflow", "99999999999999999999999", 100},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withCleanEnv(t, map[string]string{"WORKER_QUEUE_SIZE": tc.envValue}, func(t *testing.T) {
				cfg := config.LoadConfig()
				require.NotNil(t, cfg)
				assert.Equal(t, tc.expectedSize, cfg.Worker.QueueSize,
					"WORKER_QUEUE_SIZE=%q should result in QueueSize=%d", tc.envValue, tc.expectedSize)
			})
		})
	}
}

// ============================================================================
// 3. IDEMPOTENCY_TTL Malformed Strings vs Raw Integer Seconds
// ============================================================================

func TestChallenge_IdempotencyTTL_DurationsAndIntegers(t *testing.T) {
	cases := []struct {
		name        string
		envValue    string
		expectedTTL time.Duration
	}{
		// Valid time.Duration strings
		{"valid 12h", "12h", 12 * time.Hour},
		{"valid 30m", "30m", 30 * time.Minute},
		{"valid 45s", "45s", 45 * time.Second},
		{"valid compound 1h30m", "1h30m", 90 * time.Minute},
		{"valid 500ms", "500ms", 500 * time.Millisecond},

		// Raw integer seconds (no unit suffix)
		{"raw int 60 seconds", "60", 60 * time.Second},
		{"raw int 3600 seconds", "3600", 1 * time.Hour},
		{"raw int 86400 seconds", "86400", 24 * time.Hour},
		{"raw int 1 second", "1", 1 * time.Second},

		// Invalid or zero durations (must fallback to default 24h)
		{"empty string", "", 24 * time.Hour},
		{"zero duration string", "0s", 24 * time.Hour},
		{"zero integer string", "0", 24 * time.Hour},
		{"negative duration string", "-10m", 24 * time.Hour},
		{"negative integer string", "-60", 24 * time.Hour},
		{"malformed text", "invalid-ttl", 24 * time.Hour},
		{"days unit (unsupported by ParseDuration)", "7d", 24 * time.Hour},
		{"words", "one_day", 24 * time.Hour},
		{"integer overflow", "99999999999999999999999", 24 * time.Hour},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withCleanEnv(t, map[string]string{"IDEMPOTENCY_TTL": tc.envValue}, func(t *testing.T) {
				cfg := config.LoadConfig()
				require.NotNil(t, cfg)
				assert.Equal(t, tc.expectedTTL, cfg.Idempotency.TTL,
					"IDEMPOTENCY_TTL=%q should result in TTL=%v", tc.envValue, tc.expectedTTL)
			})
		})
	}
}

// ============================================================================
// 4. REDIS_ENABLED Boolean Parsing Variations
// ============================================================================

func TestChallenge_RedisEnabled_BooleanParsing(t *testing.T) {
	cases := []struct {
		name     string
		envValue string
		expected bool
	}{
		// Truthy representations
		{"lowercase true", "true", true},
		{"UPPERCASE TRUE", "TRUE", true},
		{"Title Case True", "True", true},
		{"mixed case TrUe", "TrUe", true},
		{"numeric one", "1", true},

		// Falsy representations
		{"lowercase false", "false", false},
		{"UPPERCASE FALSE", "FALSE", false},
		{"numeric zero", "0", false},
		{"empty string", "", false},
		{"yes string (unsupported)", "yes", false},
		{"on string (unsupported)", "on", false},
		{"arbitrary string", "enabled", false},
		{"negative number", "-1", false},
		{"random word", "redis", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withCleanEnv(t, map[string]string{"REDIS_ENABLED": tc.envValue}, func(t *testing.T) {
				cfg := config.LoadConfig()
				require.NotNil(t, cfg)
				assert.Equal(t, tc.expected, cfg.Redis.Enabled,
					"REDIS_ENABLED=%q should result in Enabled=%v", tc.envValue, tc.expected)
			})
		})
	}
}

// ============================================================================
// 5. REDIS_DB & Server Buffer Variations
// ============================================================================

func TestChallenge_RedisDBAndServerBuffer(t *testing.T) {
	// Valid DB 0
	withCleanEnv(t, map[string]string{"REDIS_DB": "0"}, func(t *testing.T) {
		cfg := config.LoadConfig()
		assert.Equal(t, 0, cfg.Redis.DB)
	})

	// Valid DB 15
	withCleanEnv(t, map[string]string{"REDIS_DB": "15"}, func(t *testing.T) {
		cfg := config.LoadConfig()
		assert.Equal(t, 15, cfg.Redis.DB)
	})

	// Invalid DB negative
	withCleanEnv(t, map[string]string{"REDIS_DB": "-5"}, func(t *testing.T) {
		cfg := config.LoadConfig()
		assert.Equal(t, 0, cfg.Redis.DB, "negative REDIS_DB must not be applied")
	})

	// READ_BUFFER_SIZE edge cases
	withCleanEnv(t, map[string]string{"READ_BUFFER_SIZE": "0"}, func(t *testing.T) {
		cfg := config.LoadConfig()
		assert.Equal(t, 16384, cfg.Server.ReadBufferSize, "0 buffer size should fallback to 16384")
	})

	withCleanEnv(t, map[string]string{"READ_BUFFER_SIZE": "-1024"}, func(t *testing.T) {
		cfg := config.LoadConfig()
		assert.Equal(t, 16384, cfg.Server.ReadBufferSize, "negative buffer size should fallback to 16384")
	})

	withCleanEnv(t, map[string]string{"READ_BUFFER_SIZE": "32768"}, func(t *testing.T) {
		cfg := config.LoadConfig()
		assert.Equal(t, 32768, cfg.Server.ReadBufferSize)
	})
}

// ============================================================================
// 6. KAFKA_BROKERS Comma-Separated Trimming and Fallback
// ============================================================================

func TestChallenge_KafkaBrokers_Parsing(t *testing.T) {
	// Standard comma-separated with arbitrary spaces
	withCleanEnv(t, map[string]string{"KAFKA_BROKERS": " kafka1:9092, kafka2:9092 , kafka3:9092 "}, func(t *testing.T) {
		cfg := config.LoadConfig()
		assert.Equal(t, []string{"kafka1:9092", "kafka2:9092", "kafka3:9092"}, cfg.Kafka.Brokers)
	})

	// Commas with only empty spaces -> fallback to localhost:9094
	withCleanEnv(t, map[string]string{"KAFKA_BROKERS": " ,  , , "}, func(t *testing.T) {
		cfg := config.LoadConfig()
		assert.Equal(t, []string{"localhost:9094"}, cfg.Kafka.Brokers)
	})
}

// ============================================================================
// 7. Case Sensitivity of Config Environment Keys
// ============================================================================

func TestChallenge_ConfigKeys_CaseSensitivity(t *testing.T) {
	// Verify that lowercase env keys (worker_count, redis_enabled) do NOT override uppercase standard keys
	withCleanEnv(t, map[string]string{
		"worker_count":    "42",
		"redis_enabled":   "true",
		"idempotency_ttl": "5h",
	}, func(t *testing.T) {
		cfg := config.LoadConfig()
		// worker_count was lowercase, so WORKER_COUNT override didn't trigger -> default 5
		assert.Equal(t, 5, cfg.Worker.WorkerCount, "lowercase worker_count must NOT override WORKER_COUNT")
		// redis_enabled was lowercase -> default false
		assert.False(t, cfg.Redis.Enabled, "lowercase redis_enabled must NOT override REDIS_ENABLED")
		// idempotency_ttl was lowercase -> default 24h
		assert.Equal(t, 24*time.Hour, cfg.Idempotency.TTL, "lowercase idempotency_ttl must NOT override IDEMPOTENCY_TTL")
	})

	// Verify that proper uppercase keys DO take effect
	withCleanEnv(t, map[string]string{
		"WORKER_COUNT":    "42",
		"REDIS_ENABLED":   "true",
		"IDEMPOTENCY_TTL": "5h",
	}, func(t *testing.T) {
		cfg := config.LoadConfig()
		assert.Equal(t, 42, cfg.Worker.WorkerCount)
		assert.True(t, cfg.Redis.Enabled)
		assert.Equal(t, 5*time.Hour, cfg.Idempotency.TTL)
	})
}
