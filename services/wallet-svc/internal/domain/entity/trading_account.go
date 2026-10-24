package entity

import (
	"time"

	"github.com/google/uuid"
)

// TradingAccount represents an MT4/MT5 trading account of a trader on a broker.
type TradingAccount struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey" json:"id"`
	TenantID      uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:ux_trading_accounts_number" json:"tenant_id"`
	TenantUserID  uuid.UUID `gorm:"type:uuid;not null;index" json:"tenant_user_id"`
	AccountNumber string    `gorm:"size:50;not null;uniqueIndex:ux_trading_accounts_number" json:"account_number"`
	Platform      string    `gorm:"size:8;not null;default:'MT5'" json:"platform"`
	AccountType   string    `gorm:"size:16;not null;default:'STANDARD'" json:"account_type"`
	Currency      string    `gorm:"size:8;not null;default:'USD'" json:"currency"`
	Status        string    `gorm:"size:24;not null;default:'ACTIVE'" json:"status"`
	CreatedAt     time.Time `gorm:"not null;autoCreateTime" json:"created_at"`
	UpdatedAt     time.Time `gorm:"not null;autoUpdateTime" json:"updated_at"`
}

func (TradingAccount) TableName() string {
	return "trading_accounts"
}
