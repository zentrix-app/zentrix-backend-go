package entity

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
)

// WithdrawalRequestEvent is received from Kafka topic "withdrawals-requested".
type WithdrawalRequestEvent = contracts.WithdrawalRequestEvent

// WithdrawalStatusUpdateEvent is published to Kafka topic "withdrawals-status-updated".
type WithdrawalStatusUpdateEvent = contracts.WithdrawalStatusUpdateEvent

// TrackedPayout represents the database and in-memory state of broadcast transactions awaiting 15-block confirmation.
type TrackedPayout struct {
	WithdrawalID   uuid.UUID       `json:"withdrawal_id"`
	TenantID       uuid.UUID       `json:"tenant_id"`
	TenantUserID   uuid.UUID       `json:"tenant_user_id"`
	RecipientEmail string          `json:"recipient_email"`
	ToAddress      string          `json:"to_address"`
	ReceiveAmount  decimal.Decimal `json:"receive_amount"`
	TxHash         string          `json:"tx_hash"`
	Status         string          `json:"status"`
	BroadcastAt    time.Time       `json:"broadcast_at"`
	ConfirmedBlock *int64          `json:"confirmed_block,omitempty"`
	FailureReason  *string         `json:"failure_reason,omitempty"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

// HotWalletBalanceResponse represents the balance status of the hot wallet.
type HotWalletBalanceResponse struct {
	Network      string `json:"network" example:"BNB Smart Chain (BEP-20)"`
	NativeGasBNB string `json:"native_gas_bnb" example:"3.500000"`
	TokenUSDT    string `json:"token_usdt" example:"50000.000000"`
	TrackedCount int    `json:"tracked_count" example:"5"`
}

// RetryPayoutResponse represents the acknowledgment for re-broadcasting a payout.
type RetryPayoutResponse struct {
	WithdrawalID uuid.UUID `json:"withdrawal_id" example:"a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"`
	Status       string    `json:"status" example:"BROADCAST"`
}

// PayoutHealthResponse represents health check status of the payout service.
type PayoutHealthResponse struct {
	Service       string `json:"service" example:"payout-svc"`
	Status        string `json:"status" example:"UP"`
	Timestamp     string `json:"timestamp" example:"2026-10-26T00:00:00Z"`
	ChainMode     string `json:"chain_mode" example:"mock"`
	TrackedPayout int    `json:"tracked_payout" example:"0"`
}

