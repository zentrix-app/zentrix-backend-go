package domain

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// RawBrokerTrade represents raw trade data parsed from a Broker CSV or Webhook.
type RawBrokerTrade struct {
	AccountNumber  string          `json:"account_number"`
	TicketID       string          `json:"ticket_id"`
	Symbol         string          `json:"symbol"`
	Lots           decimal.Decimal `json:"lots"`
	CloseTime      time.Time       `json:"close_time"`
	RebateAmount   decimal.Decimal `json:"rebate_amount"`
	RebateCurrency string          `json:"rebate_currency"` // USD or USC
}

// IngestTradeCommand is the standard event published to Kafka "trades-ingestion".
type IngestTradeCommand struct {
	TenantID              uuid.UUID       `json:"tenant_id"`
	TenantUserID          uuid.UUID       `json:"tenant_user_id"`
	TradingAccountID      uuid.UUID       `json:"trading_account_id"`
	ExternalTransactionID string          `json:"external_transaction_id"`
	Symbol                string          `json:"symbol"`
	Lots                  decimal.Decimal `json:"lots"`
	CloseTime             time.Time       `json:"close_time"`
	RebateAmount          decimal.Decimal `json:"rebate_amount"`
	RebateCurrency        string          `json:"rebate_currency"`
}

// TradingAccount represents the database record used to map account_number to tenant_user_id.
type TradingAccount struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey" json:"id"`
	TenantID      uuid.UUID `gorm:"type:uuid;not null;index" json:"tenant_id"`
	TenantUserID  uuid.UUID `gorm:"type:uuid;not null;index" json:"tenant_user_id"`
	AccountNumber string    `gorm:"size:50;not null;index" json:"account_number"`
	Platform      string    `gorm:"size:8;not null" json:"platform"`
	AccountType   string    `gorm:"size:16;not null" json:"account_type"`
	Currency      string    `gorm:"size:8;not null" json:"currency"`
	Status        string    `gorm:"size:24;not null;default:'ACTIVE'" json:"status"`
}

func (TradingAccount) TableName() string {
	return "trading_accounts"
}
