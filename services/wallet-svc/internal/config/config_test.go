package config

import (
	"testing"

	"github.com/shopspring/decimal"
)

func TestWithdrawalConfig_Max(t *testing.T) {
	cases := map[string]string{
		"":      "1000",
		"250.5": "250.5",
		"0":     "1000",
		"-5":    "1000",
		"abc":   "1000",
	}
	for raw, want := range cases {
		got := WithdrawalConfig{MaxAmount: raw}.Max()
		if !got.Equal(decimal.RequireFromString(want)) {
			t.Errorf("Max(%q) = %s, want %s", raw, got, want)
		}
	}
}
