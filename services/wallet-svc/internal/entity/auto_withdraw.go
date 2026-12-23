package entity

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// DefaultAutoWithdrawThreshold matches zentrix-frontend's DEFAULT_AUTO_WITHDRAW_THRESHOLD.
var DefaultAutoWithdrawThreshold = decimal.RequireFromString("100.000000")

// AutoWithdrawConfig stores a user's automatic withdrawal preference for one tenant.
type AutoWithdrawConfig struct {
	TenantID     uuid.UUID       `json:"tenant_id"`
	TenantUserID uuid.UUID       `json:"tenant_user_id"`
	Enabled      bool            `json:"enabled"`
	Threshold    decimal.Decimal `json:"threshold"`
	UserWalletID *uuid.UUID      `json:"user_wallet_id,omitempty"`
	UpdatedAt    *time.Time      `json:"updated_at,omitempty"`
	// UpdatedByAdmin is nil when the member saved the current settings.
	UpdatedByAdmin *uuid.UUID `json:"-"`
	// LastAttemptAt and LastError describe the worker's latest attempt; LastError is empty after a success.
	LastAttemptAt *time.Time `json:"last_attempt_at"`
	LastError     *string    `json:"last_error"`
	Available     bool       `json:"available"` // false while the platform has the feature switched off
}
