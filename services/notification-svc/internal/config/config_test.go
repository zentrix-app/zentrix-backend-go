package config

import (
	"os"
	"testing"
	"time"
)

func TestLoadConfig_DefaultsAndFile(t *testing.T) {
	cfg := LoadConfig()
	if cfg == nil {
		t.Fatal("expected non-nil config")
	}

	if cfg.Server.Port != "8084" {
		t.Errorf("expected default port 8084, got %s", cfg.Server.Port)
	}

	if cfg.Kafka.Topic != "notification-events" {
		t.Errorf("expected topic 'notification-events', got %s", cfg.Kafka.Topic)
	}

	if cfg.Worker.WorkerCount != 5 {
		t.Errorf("expected worker count 5, got %d", cfg.Worker.WorkerCount)
	}

	if cfg.Worker.QueueSize != 100 {
		t.Errorf("expected worker queue size 100, got %d", cfg.Worker.QueueSize)
	}

	if cfg.Redis.Host != "localhost" {
		t.Errorf("expected redis host 'localhost', got %s", cfg.Redis.Host)
	}

	if cfg.Redis.Port != "6379" {
		t.Errorf("expected redis port '6379', got %s", cfg.Redis.Port)
	}

	if cfg.Idempotency.TTL != 24*time.Hour {
		t.Errorf("expected idempotency TTL 24h, got %v", cfg.Idempotency.TTL)
	}

	if cfg.Idempotency.Prefix != "notif:event:" {
		t.Errorf("expected idempotency prefix 'notif:event:', got %s", cfg.Idempotency.Prefix)
	}

	if cfg.Email.Provider != "mock" {
		t.Errorf("expected default email provider 'mock', got %s", cfg.Email.Provider)
	}

	if cfg.Email.From.Email != "no-reply@zentrix.io" {
		t.Errorf("expected from email 'no-reply@zentrix.io', got %s", cfg.Email.From.Email)
	}
}

func TestLoadConfig_EnvOverride(t *testing.T) {
	os.Setenv("PORT", "8888")
	os.Setenv("EMAIL_PROVIDER", "smtp")
	os.Setenv("KAFKA_NOTIFICATION_TOPIC", "custom-notif-topic")
	os.Setenv("WORKER_COUNT", "10")
	os.Setenv("WORKER_QUEUE_SIZE", "250")
	os.Setenv("REDIS_ENABLED", "true")
	os.Setenv("REDIS_HOST", "redis.zentrix.internal")
	os.Setenv("REDIS_PORT", "6380")
	os.Setenv("REDIS_PASSWORD", "redispass123")
	os.Setenv("REDIS_DB", "3")
	os.Setenv("IDEMPOTENCY_TTL", "12h")
	os.Setenv("IDEMPOTENCY_PREFIX", "custom:prefix:")
	os.Setenv("TELEGRAM_ADMIN_CHAT_ID", "-1001234567890")
	os.Setenv("TELEGRAM_BOT_TOKEN", "mock_bot_token_123")

	defer func() {
		os.Unsetenv("PORT")
		os.Unsetenv("EMAIL_PROVIDER")
		os.Unsetenv("KAFKA_NOTIFICATION_TOPIC")
		os.Unsetenv("WORKER_COUNT")
		os.Unsetenv("WORKER_QUEUE_SIZE")
		os.Unsetenv("REDIS_ENABLED")
		os.Unsetenv("REDIS_HOST")
		os.Unsetenv("REDIS_PORT")
		os.Unsetenv("REDIS_PASSWORD")
		os.Unsetenv("REDIS_DB")
		os.Unsetenv("IDEMPOTENCY_TTL")
		os.Unsetenv("IDEMPOTENCY_PREFIX")
		os.Unsetenv("TELEGRAM_ADMIN_CHAT_ID")
		os.Unsetenv("TELEGRAM_BOT_TOKEN")
	}()

	cfg := LoadConfig()
	if cfg.Server.Port != "8888" {
		t.Errorf("expected overridden port 8888, got %s", cfg.Server.Port)
	}
	if cfg.Email.Provider != "smtp" {
		t.Errorf("expected overridden provider 'smtp', got %s", cfg.Email.Provider)
	}
	if cfg.Kafka.Topic != "custom-notif-topic" {
		t.Errorf("expected overridden topic 'custom-notif-topic', got %s", cfg.Kafka.Topic)
	}
	if cfg.Worker.WorkerCount != 10 {
		t.Errorf("expected overridden worker count 10, got %d", cfg.Worker.WorkerCount)
	}
	if cfg.Worker.QueueSize != 250 {
		t.Errorf("expected overridden worker queue size 250, got %d", cfg.Worker.QueueSize)
	}
	if !cfg.Redis.Enabled {
		t.Errorf("expected redis enabled true, got false")
	}
	if cfg.Redis.Host != "redis.zentrix.internal" {
		t.Errorf("expected redis host 'redis.zentrix.internal', got %s", cfg.Redis.Host)
	}
	if cfg.Redis.Port != "6380" {
		t.Errorf("expected redis port '6380', got %s", cfg.Redis.Port)
	}
	if cfg.Redis.Password != "redispass123" {
		t.Errorf("expected redis password 'redispass123', got %s", cfg.Redis.Password)
	}
	if cfg.Redis.DB != 3 {
		t.Errorf("expected redis DB 3, got %d", cfg.Redis.DB)
	}
	if cfg.Redis.Addr() != "redis.zentrix.internal:6380" {
		t.Errorf("expected redis Addr() 'redis.zentrix.internal:6380', got %s", cfg.Redis.Addr())
	}
	if cfg.Idempotency.TTL != 12*time.Hour {
		t.Errorf("expected idempotency TTL 12h, got %v", cfg.Idempotency.TTL)
	}
	if cfg.Idempotency.Prefix != "custom:prefix:" {
		t.Errorf("expected idempotency prefix 'custom:prefix:', got %s", cfg.Idempotency.Prefix)
	}
	if cfg.Telegram.AdminChatID != "-1001234567890" {
		t.Errorf("expected telegram admin chat ID '-1001234567890', got %s", cfg.Telegram.AdminChatID)
	}
	if cfg.Telegram.BotToken != "mock_bot_token_123" {
		t.Errorf("expected telegram bot token 'mock_bot_token_123', got %s", cfg.Telegram.BotToken)
	}
}

func TestLoadConfig_IdempotencyTTL_SecondsInteger(t *testing.T) {
	os.Setenv("IDEMPOTENCY_TTL", "7200")
	defer os.Unsetenv("IDEMPOTENCY_TTL")

	cfg := LoadConfig()
	if cfg.Idempotency.TTL != 2*time.Hour {
		t.Errorf("expected idempotency TTL 2h (7200s), got %v", cfg.Idempotency.TTL)
	}
}

func TestLoadConfig_InvalidNumericFallbacks(t *testing.T) {
	os.Setenv("WORKER_COUNT", "not-a-number")
	os.Setenv("WORKER_QUEUE_SIZE", "-50")
	os.Setenv("READ_BUFFER_SIZE", "bad")
	os.Setenv("REDIS_DB", "-1")
	defer func() {
		os.Unsetenv("WORKER_COUNT")
		os.Unsetenv("WORKER_QUEUE_SIZE")
		os.Unsetenv("READ_BUFFER_SIZE")
		os.Unsetenv("REDIS_DB")
	}()

	cfg := LoadConfig()
	if cfg.Worker.WorkerCount != 5 {
		t.Errorf("expected fallback worker count 5, got %d", cfg.Worker.WorkerCount)
	}
	if cfg.Worker.QueueSize != 100 {
		t.Errorf("expected fallback queue size 100, got %d", cfg.Worker.QueueSize)
	}
	if cfg.Server.ReadBufferSize != 16384 {
		t.Errorf("expected fallback read buffer size 16384, got %d", cfg.Server.ReadBufferSize)
	}
}
