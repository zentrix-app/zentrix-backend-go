package config

import (
	"os"
	"testing"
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
	defer func() {
		os.Unsetenv("PORT")
		os.Unsetenv("EMAIL_PROVIDER")
		os.Unsetenv("KAFKA_NOTIFICATION_TOPIC")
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
}
