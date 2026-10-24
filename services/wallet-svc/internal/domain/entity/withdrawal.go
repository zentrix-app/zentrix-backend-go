package entity

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

const (
	WithdrawalStatusPending     = "PENDING"
	WithdrawalStatusBroadcast   = "BROADCAST"
	WithdrawalStatusConfirmed   = "CONFIRMED"
	WithdrawalStatusFailed      = "FAILED"
	WithdrawalStatusNeedsReview = "NEEDS_REVIEW"
)

// Withdrawal represents a payout request to BEP-20 USDT.
type Withdrawal struct {
	ID              uuid.UUID       `gorm:"type:uuid;primaryKey" json:"id"`
	TenantID        uuid.UUID       `gorm:"type:uuid;not null;index" json:"tenant_id"`
	TenantUserID    uuid.UUID       `gorm:"type:uuid;not null;index" json:"tenant_user_id"`
	WalletAccountID uuid.UUID       `gorm:"type:uuid;not null;index" json:"wallet_account_id"`
	UserWalletID    uuid.UUID       `gorm:"type:uuid;not null;index" json:"user_wallet_id"`
	Amount          decimal.Decimal `gorm:"type:numeric(20,6);not null" json:"amount"` // min 10
	Fee             decimal.Decimal `gorm:"type:numeric(20,6);not null;default:0.2" json:"fee"` // 0.2 USDT
	ReceiveAmount   decimal.Decimal `gorm:"type:numeric(20,6);not null" json:"receive_amount"` // amount - fee
	Network         string          `gorm:"size:16;not null;default:'BEP20'" json:"network"`
	WalletAddress   string          `gorm:"size:42;not null" json:"wallet_address"` // snapshot at requested time
	Status          string          `gorm:"size:16;not null;default:'PENDING';index" json:"status"`
	TxHash          *string         `gorm:"size:66" json:"tx_hash,omitempty"`
	IdempotencyKey  string          `gorm:"size:64;not null;uniqueIndex:ux_withdrawals_tenant_idempotency" json:"idempotency_key"`
	RequestedAt     time.Time       `gorm:"not null;autoCreateTime" json:"requested_at"`
	BroadcastAt     *time.Time      `json:"broadcast_at,omitempty"`
	ConfirmedBlock  *int64          `gorm:"type:bigint" json:"confirmed_block,omitempty"` // requires 15 blocks
	CompletedAt     *time.Time      `json:"completed_at,omitempty"`
	FailureReason   *string         `gorm:"size:500" json:"failure_reason,omitempty"`
	ReviewedBy      *uuid.UUID      `gorm:"type:uuid" json:"reviewed_by,omitempty"`
	CreatedAt       time.Time       `gorm:"not null;autoCreateTime" json:"created_at"`
	UpdatedAt       time.Time       `gorm:"not null;autoUpdateTime" json:"updated_at"`
}

func (Withdrawal) TableName() string {
	return "withdrawals"
}
