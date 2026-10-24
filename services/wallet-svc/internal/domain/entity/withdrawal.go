package entity

import "github.com/google/uuid"

const (
	WithdrawalStatusPending   = "pending"
	WithdrawalStatusSubmitted = "submitted"
	WithdrawalStatusCompleted = "completed"
	WithdrawalStatusRejected  = "rejected"
	WithdrawalStatusCancelled = "cancelled"
)

// Withdrawal is a cash-out the exchange reported. Deposits are not recorded.
// Network is copied from the venue payload (e.g. TRC20).
type Withdrawal struct {
	BaseEntity
	TenantID             uuid.UUID `gorm:"type:uuid;not null;index;uniqueIndex:ux_withdrawals_tenant_client" json:"tenant_id"`
	TenantUserID         uuid.UUID `gorm:"type:uuid;not null;index" json:"tenant_user_id"`
	ClientWithdrawalID   string    `gorm:"size:100;not null;uniqueIndex:ux_withdrawals_tenant_client" json:"client_withdrawal_id"`
	ExchangeWithdrawalID string    `gorm:"size:120" json:"exchange_withdrawal_id"`
	Asset                string    `gorm:"size:16;not null" json:"asset"`
	Amount               Amount    `gorm:"type:numeric(38,18);not null" json:"amount"`
	Destination          string    `gorm:"size:255;not null" json:"destination"`
	Network              string    `gorm:"size:50;not null;default:''" json:"network"`
	Status               string    `gorm:"size:24;not null;index" json:"status"`
	FailureReason        string    `gorm:"size:500" json:"failure_reason,omitempty"`
}

func (Withdrawal) TableName() string { return "withdrawals" }
