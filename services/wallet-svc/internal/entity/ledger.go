package entity

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Ledger types
const (
	LedgerTypeCommission        = "COMMISSION"
	LedgerTypeCommissionRelease = "COMMISSION_RELEASE"
	LedgerTypeClawback          = "CLAWBACK"
	LedgerTypeWithdrawHold      = "WITHDRAW_HOLD"
	LedgerTypeWithdrawSuccess   = "WITHDRAW_SUCCESS"
	LedgerTypeWithdrawRefund    = "WITHDRAW_REFUND"
	LedgerTypeAdjustment        = "ADJUSTMENT"

	LedgerRefCommissionTx = "COMMISSION_TRANSACTION"
	LedgerRefWithdrawal   = "WITHDRAWAL"
	LedgerRefAdmin        = "ADMIN"
	LedgerRefSettlement   = "SETTLEMENT"
)

// WalletLedger is an immutable double-entry style audit log of every wallet balance change.
type WalletLedger struct {
	ID              uuid.UUID       `json:"id"`
	TenantID        uuid.UUID       `json:"tenant_id"`
	WalletAccountID uuid.UUID       `json:"wallet_account_id"`
	Type            string          `json:"type"`
	Amount          decimal.Decimal `json:"amount"` // always positive
	AvailableBefore decimal.Decimal `json:"available_before"`
	AvailableAfter  decimal.Decimal `json:"available_after"`
	PendingBefore   decimal.Decimal `json:"pending_before"`
	PendingAfter    decimal.Decimal `json:"pending_after"`
	HeldBefore      decimal.Decimal `json:"held_before"`
	HeldAfter       decimal.Decimal `json:"held_after"`
	ReferenceType   string          `json:"reference_type"`
	ReferenceID     uuid.UUID       `json:"reference_id"`
	CreatedAt       time.Time       `json:"created_at"`
}

// LedgerEntry is a ledger row with what it refers to, readable by people.
type LedgerEntry struct {
	WalletLedger
	Ref    string `json:"ref"`    // ticket of the trade, withdrawal id, or ""
	Reason string `json:"reason"` // clawback reason code, adjustment reason, or ""
}
