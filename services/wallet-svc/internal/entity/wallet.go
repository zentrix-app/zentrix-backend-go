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
	ID               uuid.UUID       `gorm:"type:uuid;primaryKey" json:"id"`
	TenantID         uuid.UUID       `gorm:"type:uuid;not null;uniqueIndex:ux_wallet_accounts_user_currency" json:"tenant_id"`
	TenantUserID     uuid.UUID       `gorm:"type:uuid;not null;uniqueIndex:ux_wallet_accounts_user_currency" json:"tenant_user_id"`
	Currency         string          `gorm:"size:8;not null;default:'USD';uniqueIndex:ux_wallet_accounts_user_currency" json:"currency"`
	AvailableBalance decimal.Decimal `gorm:"type:numeric(20,6);not null;default:0" json:"available_balance"` // CAN BE NEGATIVE after clawback
	PendingBalance   decimal.Decimal `gorm:"type:numeric(20,6);not null;default:0" json:"pending_balance"`   // locked in pending withdrawal
	TotalWithdrawn   decimal.Decimal `gorm:"type:numeric(20,6);not null;default:0" json:"total_withdrawn"`
	RowVersion       int64           `gorm:"not null;default:1" json:"row_version"`
	Status           string          `gorm:"size:16;not null;default:'ACTIVE'" json:"status"`
	CreatedAt        time.Time       `gorm:"not null;autoCreateTime" json:"created_at"`
	UpdatedAt        time.Time       `gorm:"not null;autoUpdateTime" json:"updated_at"`
}

func (WalletAccount) TableName() string {
	return "wallet_accounts"
}
