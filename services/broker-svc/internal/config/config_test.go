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

	if cfg.Server.Port != "8082" {
		t.Errorf("expected default port 8082, got %s", cfg.Server.Port)
	}

	if cfg.Server.ReadBufferSize <= 0 {
		t.Errorf("expected positive ReadBufferSize, got %d", cfg.Server.ReadBufferSize)
	}

	if cfg.Server.BodyLimit <= 0 {
		t.Errorf("expected positive BodyLimit, got %d", cfg.Server.BodyLimit)
	}

	if cfg.Kafka.Topics.Trade != "trades-ingestion" {
		t.Errorf("expected trade topic 'trades-ingestion', got %s", cfg.Kafka.Topics.Trade)
	}
}

func TestLoadConfig_EnvOverride(t *testing.T) {
	os.Setenv("PORT", "9999")
	os.Setenv("KAFKA_TRADE_TOPIC", "custom-trades")
	defer func() {
		os.Unsetenv("PORT")
		os.Unsetenv("KAFKA_TRADE_TOPIC")
	}()

	cfg := LoadConfig()
	if cfg.Server.Port != "9999" {
		t.Errorf("expected overridden port 9999, got %s", cfg.Server.Port)
	}
	if cfg.Kafka.Topics.Trade != "custom-trades" {
		t.Errorf("expected overridden topic 'custom-trades', got %s", cfg.Kafka.Topics.Trade)
	}
}
