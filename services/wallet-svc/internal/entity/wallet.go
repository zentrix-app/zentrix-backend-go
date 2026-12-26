package entity

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

const (
	WalletStatusActive = "ACTIVE"
	WalletStatusFrozen = "FROZEN"
)

// WalletAccount represents an internal user balance account in USD for a specific tenant.
type WalletAccount struct {
	ID               uuid.UUID       `json:"id"`
	TenantID         uuid.UUID       `json:"tenant_id"`
	TenantUserID     uuid.UUID       `json:"tenant_user_id"`
	Currency         string          `json:"currency"`
	AvailableBalance decimal.Decimal `json:"available_balance"` // CAN BE NEGATIVE after clawback
	PendingBalance   decimal.Decimal `json:"pending_balance"`   // locked in pending withdrawal
	HeldBalance      decimal.Decimal `json:"held_balance"`      // commission waiting for the broker's payment
	TotalWithdrawn   decimal.Decimal `json:"total_withdrawn"`
	RowVersion       int64           `json:"row_version"`
	Status           string          `json:"status"`
	FrozenReason     *string         `json:"frozen_reason,omitempty"` // admins only, handlers clear it for users
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
}

// WalletAdjustment is one manual balance correction by an admin; amount is signed.
type WalletAdjustment struct {
	ID              uuid.UUID       `json:"id"`
	TenantID        uuid.UUID       `json:"tenant_id"`
	TenantUserID    uuid.UUID       `json:"tenant_user_id"`
	WalletAccountID uuid.UUID       `json:"wallet_account_id"`
	Amount          decimal.Decimal `json:"amount"`
	Reason          string          `json:"reason"`
	IdempotencyKey  string          `json:"idempotency_key"`
	CreatedBy       uuid.UUID       `json:"created_by"`
	CreatedAt       time.Time       `json:"created_at"`
}
