package domain

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// WithdrawalRequestEvent is received from Kafka topic "withdrawals-requested".
type WithdrawalRequestEvent struct {
	WithdrawalID   uuid.UUID       `json:"withdrawal_id"`
	TenantID       uuid.UUID       `json:"tenant_id"`
	TenantUserID   uuid.UUID       `json:"tenant_user_id"`
	RecipientEmail string          `json:"recipient_email"`
	ToAddress      string          `json:"to_address"`
	Amount         decimal.Decimal `json:"amount"`
	Fee            decimal.Decimal `json:"fee"`
	ReceiveAmount  decimal.Decimal `json:"receive_amount"`
	Network        string          `json:"network"`
	IdempotencyKey string          `json:"idempotency_key"`
}

// WithdrawalStatusUpdateEvent is published to Kafka topic "withdrawals-status-updated".
type WithdrawalStatusUpdateEvent struct {
	WithdrawalID  uuid.UUID  `json:"withdrawal_id"`
	Status        string     `json:"status"` // BROADCAST, CONFIRMED, FAILED, NEEDS_REVIEW
	TxHash        *string    `json:"tx_hash,omitempty"`
	BlockNumber   *int64     `json:"block_number,omitempty"`
	FailureReason *string    `json:"failure_reason,omitempty"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// TrackedPayout represents the database and in-memory state of broadcast transactions awaiting 15-block confirmation.
type TrackedPayout struct {
	WithdrawalID   uuid.UUID       `gorm:"type:uuid;primaryKey" json:"withdrawal_id"`
	TenantID       uuid.UUID       `gorm:"type:uuid;not null;index" json:"tenant_id"`
	TenantUserID   uuid.UUID       `gorm:"type:uuid;not null;index" json:"tenant_user_id"`
	RecipientEmail string          `gorm:"size:255" json:"recipient_email"`
	ToAddress      string          `gorm:"size:42;not null" json:"to_address"`
	ReceiveAmount  decimal.Decimal `gorm:"type:numeric(28,6);not null" json:"receive_amount"`
	TxHash         string          `gorm:"size:66;not null;index" json:"tx_hash"`
	Status         string          `gorm:"size:24;not null;default:'BROADCAST'" json:"status"`
	BroadcastAt    time.Time       `gorm:"not null" json:"broadcast_at"`
	ConfirmedBlock *int64          `json:"confirmed_block,omitempty"`
	FailureReason  *string         `gorm:"size:500" json:"failure_reason,omitempty"`
	UpdatedAt      time.Time       `gorm:"not null" json:"updated_at"`
}

func (TrackedPayout) TableName() string {
	return "payout_transactions"
}
