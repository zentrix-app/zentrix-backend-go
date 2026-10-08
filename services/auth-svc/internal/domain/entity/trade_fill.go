package entity

import "github.com/google/uuid"

// TradeFill is one exchange execution and the transaction history row.
// One order may produce many fills; each fill is stored once by ExchangeFillID.
type TradeFill struct {
	ImmutableEntity
	TenantID       uuid.UUID `gorm:"type:uuid;not null;index;uniqueIndex:ux_trade_fills_tenant_exchange" json:"tenant_id"`
	OrderID        uuid.UUID `gorm:"type:uuid;not null;index" json:"order_id"`
	ExchangeFillID string    `gorm:"size:120;not null;uniqueIndex:ux_trade_fills_tenant_exchange" json:"exchange_fill_id"`
	Asset          string    `gorm:"size:16;not null" json:"asset"`
	Quantity       Amount    `gorm:"type:numeric(38,18);not null" json:"quantity"`
	Price          Amount    `gorm:"type:numeric(38,18);not null" json:"price"`
	FeeAsset       string    `gorm:"size:16;not null" json:"fee_asset"`
	FeeAmount      Amount    `gorm:"type:numeric(38,18);not null" json:"fee_amount"`
}

func (TradeFill) TableName() string { return "trade_fills" }
