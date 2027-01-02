package entity

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// PlatformFeeRate is what Zentrix takes per lot of one symbol of a broker, "*" being every other symbol.
type PlatformFeeRate struct {
	ID            uuid.UUID       `json:"id"`
	TenantID      uuid.UUID       `json:"tenant_id"`
	Symbol        string          `json:"symbol"`
	UsdPerLot     decimal.Decimal `json:"usd_per_lot"`
	EffectiveFrom time.Time       `json:"effective_from"`
}

// PlatformTransfer is money an admin moved from the treasury to Zentrix's own wallet; the server only records it.
type PlatformTransfer struct {
	ID            uuid.UUID       `json:"id"`
	AmountUsd     decimal.Decimal `json:"amount_usd"`
	ToAddress     string          `json:"to_address"`
	TxHash        string          `json:"tx_hash"`
	Note          string          `json:"note"`
	TransferredAt time.Time       `json:"transferred_at"`
	CreatedAt     time.Time       `json:"created_at"`
	VoidedAt      *time.Time      `json:"voided_at"`
	VoidReason    string          `json:"void_reason"`
}
