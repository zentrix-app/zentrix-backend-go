package entity

import "github.com/google/uuid"

// TenantUser is a user's membership on one exchange, including F0/F1/F2 placement.
type TenantUser struct {
	BaseEntity
	TenantID           uuid.UUID  `gorm:"type:uuid;not null;index;uniqueIndex:ux_tenant_users_membership_active,where:is_deleted = false" json:"tenant_id"`
	UserID             uint       `gorm:"not null;index;uniqueIndex:ux_tenant_users_membership_active,where:is_deleted = false" json:"user_id"`
	ExternalCustomerID string     `gorm:"size:100;index" json:"external_customer_id,omitempty"`
	ParentTenantUserID *uuid.UUID `gorm:"type:uuid;index" json:"parent_tenant_user_id,omitempty"`
	LevelID            *uuid.UUID `gorm:"type:uuid;index" json:"level_id,omitempty"`
	KYCStatus          string     `gorm:"size:24;not null;default:pending" json:"kyc_status"`
	KYCLevel           int16      `gorm:"not null;default:0" json:"kyc_level"`
	TradingStatus      string     `gorm:"size:24;not null;default:enabled" json:"trading_status"`
	Status             string     `gorm:"size:24;not null;default:active;index" json:"status"`
}

func (TenantUser) TableName() string {
	return "tenant_users"
}
