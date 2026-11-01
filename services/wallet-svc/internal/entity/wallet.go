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
	TotalWithdrawn   decimal.Decimal `json:"total_withdrawn"`
	RowVersion       int64           `json:"row_version"`
	Status           string          `json:"status"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
}

func (WalletAccount) TableName() string {
	return "wallet_accounts"
}
