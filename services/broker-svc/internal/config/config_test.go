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

	if cfg.StatementPullHourUTC != 2 {
		t.Errorf("expected default statement pull hour 2, got %d", cfg.StatementPullHourUTC)
	}
}

func TestLoadConfig_EnvOverride(t *testing.T) {
	os.Setenv("PORT", "9999")
	os.Setenv("BROKER_STATEMENT_PULL_HOUR_UTC", "5")
	defer func() {
		os.Unsetenv("PORT")
		os.Unsetenv("BROKER_STATEMENT_PULL_HOUR_UTC")
	}()

	cfg := LoadConfig()
	if cfg.Server.Port != "9999" {
		t.Errorf("expected overridden port 9999, got %s", cfg.Server.Port)
	}
	if cfg.StatementPullHourUTC != 5 {
		t.Errorf("expected overridden statement pull hour 5, got %d", cfg.StatementPullHourUTC)
	}
}
