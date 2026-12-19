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
}
