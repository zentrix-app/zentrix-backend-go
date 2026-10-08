package entity

import "github.com/google/uuid"

const (
	OrderStatusPending   = "pending"
	OrderStatusSubmitted = "submitted"
	OrderStatusRejected  = "rejected"
	OrderStatusFilled    = "filled"
	OrderStatusCancelled = "cancelled"
)

// Order is a trade the exchange reported for a tenant user. This service
// does not decide whether the venue accepts the order.
type Order struct {
	BaseEntity
	TenantID        uuid.UUID `gorm:"type:uuid;not null;index;uniqueIndex:ux_orders_tenant_client" json:"tenant_id"`
	TenantUserID    uuid.UUID `gorm:"type:uuid;not null;index" json:"tenant_user_id"`
	ClientOrderID   string    `gorm:"size:100;not null;uniqueIndex:ux_orders_tenant_client" json:"client_order_id"`
	ExchangeOrderID string    `gorm:"size:120" json:"exchange_order_id"`
	Market          string    `gorm:"size:40;not null;index" json:"market"`
	Side            string    `gorm:"size:8;not null" json:"side"`
	OrderType       string    `gorm:"column:order_type;size:16;not null" json:"order_type"`
	Asset           string    `gorm:"size:16;not null" json:"asset"`
	Quantity        Amount    `gorm:"type:numeric(38,18);not null" json:"quantity"`
	LimitPrice      *Amount   `gorm:"type:numeric(38,18)" json:"limit_price,omitempty"`
	Status          string    `gorm:"size:24;not null;index" json:"status"`
	FailureReason   string    `gorm:"size:500" json:"failure_reason,omitempty"`
}

func (Order) TableName() string { return "orders" }
