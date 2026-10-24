package entity

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Ledger types
const (
	LedgerTypeCommission      = "COMMISSION"
	LedgerTypeClawback        = "CLAWBACK"
	LedgerTypeWithdrawHold    = "WITHDRAW_HOLD"
	LedgerTypeWithdrawSuccess = "WITHDRAW_SUCCESS"
	LedgerTypeWithdrawRefund  = "WITHDRAW_REFUND"
	LedgerTypeAdjustment      = "ADJUSTMENT"

	LedgerRefCommissionTx = "COMMISSION_TRANSACTION"
	LedgerRefWithdrawal   = "WITHDRAWAL"
	LedgerRefAdmin        = "ADMIN"
)

// WalletLedger is an immutable double-entry style audit log of every wallet balance change.
type WalletLedger struct {
	ID              uuid.UUID       `gorm:"type:uuid;primaryKey" json:"id"`
	TenantID        uuid.UUID       `gorm:"type:uuid;not null;index" json:"tenant_id"`
	WalletAccountID uuid.UUID       `gorm:"type:uuid;not null;index" json:"wallet_account_id"`
	Type            string          `gorm:"size:24;not null" json:"type"`
	Amount          decimal.Decimal `gorm:"type:numeric(20,6);not null" json:"amount"` // always positive
	AvailableBefore decimal.Decimal `gorm:"type:numeric(20,6);not null" json:"available_before"`
	AvailableAfter  decimal.Decimal `gorm:"type:numeric(20,6);not null" json:"available_after"`
	PendingBefore   decimal.Decimal `gorm:"type:numeric(20,6);not null" json:"pending_before"`
	PendingAfter    decimal.Decimal `gorm:"type:numeric(20,6);not null" json:"pending_after"`
	ReferenceType   string          `gorm:"size:32;not null;index" json:"reference_type"`
	ReferenceID     uuid.UUID       `gorm:"type:uuid;not null;index" json:"reference_id"`
	CreatedAt       time.Time       `gorm:"not null;autoCreateTime" json:"created_at"`
}

func (WalletLedger) TableName() string {
	return "wallet_ledgers"
}
