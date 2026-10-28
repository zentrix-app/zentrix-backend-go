package entity

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

const (
	TransactionTypeTrade    = "TRADE"
	TransactionTypeClawback = "CLAWBACK"

	TransactionStatusPending   = "PENDING"
	TransactionStatusProcessed = "PROCESSED"
	TransactionStatusFailed    = "FAILED"
)

// Transaction represents a closed trade reported by the broker, or a clawback deduction.
type Transaction struct {
	ID                    uuid.UUID       `gorm:"type:uuid;primaryKey" json:"id"`
	TenantID              uuid.UUID       `gorm:"type:uuid;not null;uniqueIndex:ux_transactions_tenant_external" json:"tenant_id"`
	// TenantUserID is the trader; nil when the trading account has no Zentrix
	// member yet (the tenant's F0 then keeps 100%).
	TenantUserID          *uuid.UUID      `gorm:"type:uuid;index" json:"tenant_user_id,omitempty"`
	TradingAccountID      uuid.UUID       `gorm:"type:uuid;not null;index" json:"trading_account_id"`
	ExternalTransactionID string          `gorm:"column:external_transaction_id;size:120;not null;uniqueIndex:ux_transactions_tenant_external" json:"external_transaction_id"`
	Type                  string          `gorm:"size:16;not null;default:'TRADE'" json:"type"`
	OriginalTransactionID *uuid.UUID      `gorm:"type:uuid;index" json:"original_transaction_id,omitempty"`
	Symbol                string          `gorm:"size:20;not null" json:"symbol"`
	Lots                  decimal.Decimal `gorm:"type:numeric(12,2);not null;default:0" json:"lots"`
	OpenTime              *time.Time      `json:"open_time,omitempty"`
	CloseTime             time.Time       `gorm:"not null;index" json:"close_time"`
	RebateAmount          decimal.Decimal `gorm:"type:numeric(20,6);not null" json:"rebate_amount"`
	RebateCurrency        string          `gorm:"size:8;not null;default:'USD'" json:"rebate_currency"`
	RebateUsd             decimal.Decimal `gorm:"type:numeric(20,6);not null" json:"rebate_usd"` // P
	Status                string          `gorm:"size:16;not null;default:'PENDING'" json:"status"`
	ReceivedAt            time.Time       `gorm:"not null;autoCreateTime" json:"received_at"`
	CreatedAt             time.Time       `gorm:"not null;autoCreateTime" json:"created_at"`
	UpdatedAt             time.Time       `gorm:"not null;autoUpdateTime" json:"updated_at"`
}

func (Transaction) TableName() string {
	return "transactions"
}
