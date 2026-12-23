package entity

import (
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
)

// WithdrawalRequestEvent is received from event topic "withdrawals-requested".
type WithdrawalRequestEvent = contracts.WithdrawalRequestEvent

// WithdrawalStatusUpdateEvent is published to event topic "withdrawals-status-updated".
type WithdrawalStatusUpdateEvent = contracts.WithdrawalStatusUpdateEvent

// StatusSigning marks a payout claimed by a worker; once TxHash is set the transfer may already be on chain.
const StatusSigning = "SIGNING"

// TrackedPayout is the payout-svc record of one withdrawal transfer.
type TrackedPayout struct {
	WithdrawalID   uuid.UUID       `json:"withdrawal_id"`
	TenantID       uuid.UUID       `json:"tenant_id"`
	TenantUserID   uuid.UUID       `json:"tenant_user_id"`
	RecipientEmail string          `json:"recipient_email"`
	ToAddress      string          `json:"to_address"`
	Amount         decimal.Decimal `json:"amount"`
	Fee            decimal.Decimal `json:"fee"`
	ReceiveAmount  decimal.Decimal `json:"receive_amount"`
	TxHash         string          `json:"tx_hash"`
	Status         string          `json:"status"`
	BroadcastAt    time.Time       `json:"broadcast_at"`
	ConfirmedBlock *int64          `json:"confirmed_block,omitempty"`
	FailureReason  *string         `json:"failure_reason,omitempty"`
	UpdatedAt      time.Time       `json:"updated_at"`
	// ExpiresAt is the deadline signed into the transfer; nil when unsigned or signed before it was recorded.
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	// VaultAddress and ChainID are what the transfer was signed for; empty when unsigned or signed before they were recorded.
	VaultAddress string `json:"vault_address,omitempty"`
	ChainID      int64  `json:"chain_id,omitempty"`
}

// SignedTransfer is what must be recorded before a signed transfer may be broadcast.
type SignedTransfer struct {
	TxHash       string
	ExpiresAt    time.Time
	VaultAddress string
	ChainID      int64
}

// HotWalletBalanceResponse represents the balance status of the hot wallet.
type HotWalletBalanceResponse struct {
	Network      string `json:"network" example:"BNB Smart Chain (BEP-20)"`
	NativeGasBNB string `json:"native_gas_bnb" example:"3.500000"`
	TokenUSDT    string `json:"token_usdt" example:"50000.000000"`
	TrackedCount int    `json:"tracked_count" example:"5"`
}

// PayoutHealthResponse represents health check status of the payout service.
type PayoutHealthResponse struct {
	Service       string `json:"service" example:"payout-svc"`
	Status        string `json:"status" example:"UP"`
	Timestamp     string `json:"timestamp" example:"2026-10-26T00:00:00Z"`
	ChainMode     string `json:"chain_mode" example:"mock"`
	TrackedPayout int    `json:"tracked_payout" example:"0"`
}

// WithdrawalRecord is the withdrawals row wallet-svc wrote when it held the money.
type WithdrawalRecord struct {
	TenantID      uuid.UUID
	TenantUserID  uuid.UUID
	Amount        decimal.Decimal
	Fee           decimal.Decimal
	ReceiveAmount decimal.Decimal
	WalletAddress string
	Status        string
}

// Matches reports whether the request asks for exactly what was recorded.
func (w *WithdrawalRecord) Matches(req *WithdrawalRequestEvent) bool {
	return w.TenantID == req.TenantID && w.TenantUserID == req.TenantUserID &&
		w.Amount.Equal(req.Amount) && w.Fee.Equal(req.Fee) && w.ReceiveAmount.Equal(req.ReceiveAmount) &&
		strings.EqualFold(w.WalletAddress, req.ToAddress)
}
