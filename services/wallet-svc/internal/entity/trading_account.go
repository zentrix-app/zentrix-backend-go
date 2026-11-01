package entity

import (
	"time"

	"github.com/google/uuid"
)

// TradingAccount represents an MT4/MT5 trading account of a trader on a broker.
type TradingAccount struct {
	ID            uuid.UUID `json:"id"`
	TenantID      uuid.UUID `json:"tenant_id"`
	TenantUserID  uuid.UUID `json:"tenant_user_id"`
	AccountNumber string    `json:"account_number"`
	Platform      string    `json:"platform"`
	AccountType   string    `json:"account_type"`
	Currency      string    `json:"currency"`
	Status        string    `json:"status"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func (TradingAccount) TableName() string {
	return "trading_accounts"
}
