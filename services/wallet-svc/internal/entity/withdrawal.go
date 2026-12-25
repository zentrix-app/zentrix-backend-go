package entity

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
)

// Withdrawal statuses
const (
	WithdrawalStatusPending     = contracts.WithdrawalStatusPending
	WithdrawalStatusBroadcast   = contracts.WithdrawalStatusBroadcast
	WithdrawalStatusConfirmed   = contracts.WithdrawalStatusConfirmed
	WithdrawalStatusFailed      = contracts.WithdrawalStatusFailed
	WithdrawalStatusNeedsReview = contracts.WithdrawalStatusNeedsReview
	// WithdrawalStatusPendingApproval is held in the ledger but was never handed to payout-svc.
	WithdrawalStatusPendingApproval = "PENDING_APPROVAL"
)

// Withdrawal sources
const (
	WithdrawalSourceManual = "MANUAL"
	WithdrawalSourceAuto   = "AUTO"
)

// FailureCanceledByMember is the failure_reason of a withdrawal its member took back; clients match on it.
const FailureCanceledByMember = "canceled_by_member"

// InFlightWithdrawalStatuses still hold money in pending_balance.
var InFlightWithdrawalStatuses = []string{
	WithdrawalStatusPending, WithdrawalStatusPendingApproval, WithdrawalStatusBroadcast, WithdrawalStatusNeedsReview,
}

// Financial thresholds and network defaults for withdrawals
const (
	MinWithdrawalAmountUSDT = 10.0
	WithdrawalFeeUSDT       = 0.2
	NetworkBEP20            = contracts.NetworkBEP20
)

var (
	// DefaultMinWithdrawal is the minimum allowed withdrawal amount (10.0 USDT).
	DefaultMinWithdrawal = decimal.RequireFromString("10.0")
	// DefaultWithdrawalFee is the fixed network processing fee (0.20 USDT).
	DefaultWithdrawalFee = decimal.RequireFromString("0.2")
)

// Withdrawal represents a payout request to BEP-20 USDT.
type Withdrawal struct {
	ID              uuid.UUID       `json:"id"`
	TenantID        uuid.UUID       `json:"tenant_id"`
	TenantUserID    uuid.UUID       `json:"tenant_user_id"`
	WalletAccountID uuid.UUID       `json:"wallet_account_id"`
	UserWalletID    uuid.UUID       `json:"user_wallet_id"`
	Amount          decimal.Decimal `json:"amount"`         // min 10
	Fee             decimal.Decimal `json:"fee"`            // 0.2 USDT
	ReceiveAmount   decimal.Decimal `json:"receive_amount"` // amount - fee
	Network         string          `json:"network"`
	WalletAddress   string          `json:"wallet_address"` // snapshot at requested time
	Status          string          `json:"status"`
	TxHash          *string         `json:"tx_hash,omitempty"`
	IdempotencyKey  string          `json:"idempotency_key"`
	RequestedAt     time.Time       `json:"requested_at"`
	BroadcastAt     *time.Time      `json:"broadcast_at,omitempty"`
	ConfirmedBlock  *int64          `json:"confirmed_block,omitempty"` // requires 15 blocks
	CompletedAt     *time.Time      `json:"completed_at,omitempty"`
	FailureReason   *string         `json:"failure_reason,omitempty"`
	ReviewedBy      *uuid.UUID      `json:"reviewed_by,omitempty"`
	ApprovedBy      *uuid.UUID      `json:"approved_by,omitempty"`
	ApprovedAt      *time.Time      `json:"approved_at,omitempty"`
	Source          string          `json:"source"` // MANUAL or AUTO
	// RequestedByAdmin created it in the member's place, or last changed the auto-withdraw setting behind it.
	RequestedByAdmin *uuid.UUID `json:"requested_by_admin,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}
