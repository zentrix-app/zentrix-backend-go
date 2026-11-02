package contracts

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Payout and withdrawal Kafka topics
const (
	TopicWithdrawalsRequested     = "withdrawals-requested"
	TopicWithdrawalsStatusUpdated = "withdrawals-status-updated"
)

// Withdrawal statuses across services
const (
	WithdrawalStatusPending     = "PENDING"
	WithdrawalStatusBroadcast   = "BROADCAST"
	WithdrawalStatusConfirmed   = "CONFIRMED"
	WithdrawalStatusFailed      = "FAILED"
	WithdrawalStatusNeedsReview = "NEEDS_REVIEW"
)

// Supported blockchain networks for payouts
const (
	NetworkBEP20 = "BEP20"
)

// WithdrawalRequestEvent is published to Kafka topic "withdrawals-requested".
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
	WithdrawalID  uuid.UUID `json:"withdrawal_id"`
	Status        string    `json:"status"` // BROADCAST, CONFIRMED, FAILED, NEEDS_REVIEW
	TxHash        *string   `json:"tx_hash,omitempty"`
	BlockNumber   *int64    `json:"block_number,omitempty"`
	FailureReason *string   `json:"failure_reason,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
}
