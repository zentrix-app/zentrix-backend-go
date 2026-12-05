package config

import (
	"os"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func TestLoadConfig_DefaultsAndFile(t *testing.T) {
	cfg := LoadConfig()
	if cfg == nil {
		t.Fatal("expected non-nil config")
	}

	if cfg.Server.Port != "8083" {
		t.Errorf("expected default port 8083, got %s", cfg.Server.Port)
	}

	if cfg.Blockchain.Mode != "mock" {
		t.Errorf("expected default chain mode 'mock', got %s", cfg.Blockchain.Mode)
	}

	if cfg.Blockchain.RequiredConfirmations != 15 {
		t.Errorf("expected 15 required confirmations, got %d", cfg.Blockchain.RequiredConfirmations)
	}

	if cfg.Events.Topics.Request != "withdrawals-requested" {
		t.Errorf("expected request topic 'withdrawals-requested', got %s", cfg.Events.Topics.Request)
	}

	if cfg.Blockchain.TimeoutDuration() != 120*time.Minute {
		t.Errorf("expected 120m timeout, got %v", cfg.Blockchain.TimeoutDuration())
	}
}

func TestLoadConfig_EnvOverride(t *testing.T) {
	os.Setenv("PORT", "8889")
	os.Setenv("CHAIN_MODE", "bsc")
	os.Setenv("REQUIRED_CONFIRMATIONS", "20")
	defer func() {
		os.Unsetenv("PORT")
		os.Unsetenv("CHAIN_MODE")
		os.Unsetenv("REQUIRED_CONFIRMATIONS")
	}()

	cfg := LoadConfig()
	if cfg.Server.Port != "8889" {
		t.Errorf("expected overridden port 8889, got %s", cfg.Server.Port)
	}
	if cfg.Blockchain.Mode != "bsc" {
		t.Errorf("expected overridden chain mode 'bsc', got %s", cfg.Blockchain.Mode)
	}
	if cfg.Blockchain.RequiredConfirmations != 20 {
		t.Errorf("expected overridden confirmations 20, got %d", cfg.Blockchain.RequiredConfirmations)
	}
}

func TestLoadConfig_ChainIDAutoDetectAndLimitDefaults(t *testing.T) {
	cfg := LoadConfig()
	if cfg.Blockchain.ChainID != 0 {
		t.Errorf("expected chain id 0 (auto-detect), got %d", cfg.Blockchain.ChainID)
	}
	if !cfg.Blockchain.MaxPayout().Equal(decimal.NewFromInt(1000)) {
		t.Errorf("expected max payout 1000, got %s", cfg.Blockchain.MaxPayout())
	}
	if !cfg.Blockchain.DailyLimit().Equal(decimal.NewFromInt(5000)) {
		t.Errorf("expected daily limit 5000, got %s", cfg.Blockchain.DailyLimit())
	}
}

func TestLoadConfig_LimitEnvOverride(t *testing.T) {
	t.Setenv("PAYOUT_MAX_AMOUNT", "250.5")
	t.Setenv("PAYOUT_DAILY_LIMIT", "2000")
	t.Setenv("CHAIN_ID", "97")
	cfg := LoadConfig()
	if !cfg.Blockchain.MaxPayout().Equal(decimal.RequireFromString("250.5")) {
		t.Errorf("expected max payout 250.5, got %s", cfg.Blockchain.MaxPayout())
	}
	if !cfg.Blockchain.DailyLimit().Equal(decimal.NewFromInt(2000)) {
		t.Errorf("expected daily limit 2000, got %s", cfg.Blockchain.DailyLimit())
	}
	if cfg.Blockchain.ChainID != 97 {
		t.Errorf("expected chain id 97, got %d", cfg.Blockchain.ChainID)
	}
}
