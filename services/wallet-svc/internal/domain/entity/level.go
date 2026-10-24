package entity

import "github.com/google/uuid"

// Level is a referral-tree floor for a tenant, e.g. F0, F1, F2.
// It is not a VIP package and does not carry rank or permissions.
type Level struct {
	BaseEntity
	TenantID    uuid.UUID `gorm:"type:uuid;not null;index;uniqueIndex:ux_levels_code_active,where:is_deleted = false" json:"tenant_id"`
	Code        string    `gorm:"size:50;not null;uniqueIndex:ux_levels_code_active,where:is_deleted = false" json:"code"`
	Name        string    `gorm:"size:100;not null" json:"name"`
	Description string    `gorm:"type:text" json:"description"`
}

func (Level) TableName() string {
	return "levels"
}
