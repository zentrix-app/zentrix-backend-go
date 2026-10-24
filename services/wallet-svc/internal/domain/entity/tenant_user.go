package entity

import (
	"time"

	"github.com/google/uuid"
)

// Roles in Zentrix Affiliate
const (
	RoleF0 = "F0" // Master IB (created by Admin, 1 per broker)
	RoleF1 = "F1" // Tier 1 IB
	RoleF2 = "F2" // Trader (lowest tier)
)

// TenantUser represents a user's role and placement in a tenant's affiliate tree.
type TenantUser struct {
	ID                 uuid.UUID  `gorm:"type:uuid;primaryKey" json:"id"`
	TenantID           uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex:ux_tenant_users_membership" json:"tenant_id"`
	UserID             uint64     `gorm:"not null;uniqueIndex:ux_tenant_users_membership" json:"user_id"`
	ExternalUserUUID   string     `gorm:"column:external_user_uuid;size:100;not null;uniqueIndex:ux_tenant_users_external_uuid" json:"external_user_uuid"`
	Role               string     `gorm:"size:4;not null" json:"role"`
	ReferralCode       *string    `gorm:"size:20" json:"referral_code,omitempty"`
	ParentTenantUserID *uuid.UUID `gorm:"type:uuid;index" json:"parent_tenant_user_id,omitempty"`
	TreePath           string     `gorm:"size:500;not null;default:'';index" json:"tree_path"`
	LinkedAt           *time.Time `json:"linked_at,omitempty"`
	Status             string     `gorm:"size:24;not null;default:'ACTIVE'" json:"status"`
	CreatedAt          time.Time  `gorm:"not null;autoCreateTime" json:"created_at"`
	UpdatedAt          time.Time  `gorm:"not null;autoUpdateTime" json:"updated_at"`
}

func (TenantUser) TableName() string {
	return "tenant_users"
}
