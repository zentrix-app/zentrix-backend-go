package entity

import (
	"testing"
	"time"
)

func TestPeriodEnd(t *testing.T) {
	for _, c := range []struct {
		mode      SettlementMode
		now, want string
	}{
		{SettlementModeDaily, "2026-10-14T03:59:59Z", "2026-10-13"}, // yesterday's statement may still be on its way
		{SettlementModeDaily, "2026-10-14T04:00:00Z", "2026-10-14"},
		{SettlementModeDaily, "2026-10-14T10:59:59+07:00", "2026-10-13"},
		{SettlementModeWeekly, "2026-10-12T03:59:59Z", "2026-10-05"}, // the 12th is a Monday
		{SettlementModeWeekly, "2026-10-12T04:00:00Z", "2026-10-12"},
		{SettlementModeWeekly, "2026-10-18T23:00:00Z", "2026-10-12"},
		{SettlementModeMonthly, "2027-01-01T03:59:59Z", "2026-12-01"},
		{SettlementModeMonthly, "2027-01-01T04:00:00Z", "2027-01-01"},
		{SettlementModeMonthly, "2028-02-29T12:00:00Z", "2028-02-01"},
	} {
		now, err := time.Parse(time.RFC3339, c.now)
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := c.mode.PeriodEnd(now); !ok || got.Format(time.RFC3339) != c.want+"T00:00:00Z" {
			t.Errorf("%s at %s = %s", c.mode, c.now, got)
		}
	}
	for _, mode := range []SettlementMode{SettlementModeManual, SettlementModeRealtime} {
		if _, ok := mode.PeriodEnd(time.Now()); ok {
			t.Errorf("%s has periods", mode)
		}
	}
}
