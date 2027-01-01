package entity

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Who made a settlement.
const (
	SettlementSourceManual   = "MANUAL"
	SettlementSourceSchedule = "SCHEDULE"
	SettlementSourceRealtime = "REALTIME"
)

// SettlementMode is how a broker's settlements are made.
type SettlementMode string

const (
	// SettlementModeManual leaves it to a super admin; it is the mode of a broker without a rule.
	SettlementModeManual  SettlementMode = "MANUAL"
	SettlementModeDaily   SettlementMode = "DAILY"
	SettlementModeWeekly  SettlementMode = "WEEKLY"
	SettlementModeMonthly SettlementMode = "MONTHLY"
	// SettlementModeRealtime settles and releases trades as soon as money read from the chain covers them.
	SettlementModeRealtime SettlementMode = "REALTIME"
)

func (m SettlementMode) Valid() bool {
	switch m {
	case SettlementModeManual, SettlementModeDaily, SettlementModeWeekly, SettlementModeMonthly, SettlementModeRealtime:
		return true
	}
	return false
}

// scheduleDelay leaves the statement puller, which starts at 02:00 UTC, time to bring the trades a webhook lost.
const scheduleDelay = 4 * time.Hour

// PeriodEnd is the end of the last period that is due at now; ok is false for modes without periods.
func (m SettlementMode) PeriodEnd(now time.Time) (end time.Time, ok bool) {
	day := now.UTC().Add(-scheduleDelay).Truncate(24 * time.Hour)
	switch m {
	case SettlementModeDaily:
		return day, true
	case SettlementModeWeekly:
		return day.AddDate(0, 0, -(int(day.Weekday())+6)%7), true
	case SettlementModeMonthly:
		return time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, time.UTC), true
	}
	return time.Time{}, false
}

// SettlementRule is one broker's automation; Active is false while the broker is suspended or being set up.
type SettlementRule struct {
	TenantID    uuid.UUID
	Mode        SettlementMode
	Active      bool
	LastCutoff  *time.Time
	BlockedDate *string
}

// BrokerWallet is an address the broker pays from.
type BrokerWallet struct {
	ID        uuid.UUID `json:"id"`
	TenantID  uuid.UUID `json:"tenant_id"`
	Address   string    `json:"address"`
	Label     string    `json:"label"`
	CreatedAt time.Time `json:"created_at"`
}

// WaitingDeposit is a received transfer with money no settlement has used.
type WaitingDeposit struct {
	ID         uuid.UUID
	TxHash     string
	Remaining  decimal.Decimal
	ReceivedAt time.Time
}
