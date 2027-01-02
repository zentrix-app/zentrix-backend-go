package entity

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

const (
	TransactionTypeTrade    = "TRADE"
	TransactionTypeClawback = "CLAWBACK"

	// TransactionStatusPending is a trade whose trader has no place in the tree yet: nobody is paid until the broker gives him one.
	TransactionStatusPending   = "PENDING"
	TransactionStatusProcessed = "PROCESSED"
	TransactionStatusFailed    = "FAILED"
)

// Transaction represents a closed trade reported by the broker, or a clawback deduction.
type Transaction struct {
	ID       uuid.UUID `json:"id"`
	TenantID uuid.UUID `json:"tenant_id"`
	// TenantUserID is the trader; nil when the trading account has no Zentrix member yet.
	TenantUserID          *uuid.UUID      `json:"tenant_user_id,omitempty"`
	TradingAccountID      uuid.UUID       `json:"trading_account_id"`
	ExternalTransactionID string          `json:"external_transaction_id"`
	Type                  string          `json:"type"`
	OriginalTransactionID *uuid.UUID      `json:"original_transaction_id,omitempty"`
	Symbol                string          `json:"symbol"`
	Lots                  decimal.Decimal `json:"lots"`
	OpenTime              *time.Time      `json:"open_time,omitempty"`
	CloseTime             time.Time       `json:"close_time"`
	RebateAmount          decimal.Decimal `json:"rebate_amount"`
	RebateCurrency        string          `json:"rebate_currency"`
	RebateUsd             decimal.Decimal `json:"rebate_usd"` // what the broker pays
	// The platform fee is for admins only, so it is never serialized with the entity. It has the sign of RebateUsd.
	PlatformFeeUsd    decimal.Decimal  `json:"-"`
	PlatformFeePerLot *decimal.Decimal `json:"-"`
	// PlatformFeeHeld is true until the settlement of the trade is released.
	PlatformFeeHeld bool       `json:"-"`
	Status          string     `json:"status"`
	SettlementID    *uuid.UUID `json:"settlement_id,omitempty"`
	// F0TenantUserID is the F0 the trade was split under, nil while it is PENDING.
	F0TenantUserID *uuid.UUID `json:"-"`
	// F1TenantUserID is the F1 the trade was split under, also when his share was zero; nil when the F0 kept everything.
	F1TenantUserID *uuid.UUID `json:"-"`
	ClawbackReason *string    `json:"clawback_reason,omitempty"`
	ReceivedAt     time.Time  `json:"received_at"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// NetUsd is P: what the F0, F1 and F2 split, and the only total a member may see.
func (t *Transaction) NetUsd() decimal.Decimal { return t.RebateUsd.Sub(t.PlatformFeeUsd) }
