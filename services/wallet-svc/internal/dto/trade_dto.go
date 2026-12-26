package dto

import "github.com/shopspring/decimal"

// IngestTradeRequest represents broker trade settlement payload.
type IngestTradeRequest struct {
	TenantID              string          `json:"tenant_id" example:"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`
	TenantUserID          string          `json:"tenant_user_id" example:"c2d3e4f5-a1b2-c3d4-e5f6-a7b8c9d0e1f2"`
	TradingAccountID      string          `json:"trading_account_id" example:"a1b2c3d4-e5f6-a7b8-c9d0-e1f2a3b4c5d6"`
	ExternalTransactionID string          `json:"external_transaction_id" example:"TX-123456"`
	Symbol                string          `json:"symbol" example:"XAUUSD"`
	Lots                  decimal.Decimal `json:"lots" example:"1.50"`
	CloseTime             string          `json:"close_time" example:"2026-10-24T15:00:00Z"`
	RebateAmount          string          `json:"rebate_amount" example:"15.000000"`
	RebateCurrency        string          `json:"rebate_currency" example:"USD"`
}

// ClawbackTradeRequest represents request to clawback a previously settled trade commission.
type ClawbackTradeRequest struct {
	TenantID                      string `json:"tenant_id" example:"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`
	ExternalTransactionID         string `json:"external_transaction_id" example:"CLAW-9988"`
	OriginalExternalTransactionID string `json:"original_external_transaction_id" example:"TX-123456"`
	CloseTime                     string `json:"close_time" example:"2026-10-24T16:00:00Z"`
	RecallAmount                  string `json:"recall_amount" example:"15.000000"`
	Currency                      string `json:"currency" example:"USD"`
	Reason                        string `json:"reason" example:"SCALPING"`
}
