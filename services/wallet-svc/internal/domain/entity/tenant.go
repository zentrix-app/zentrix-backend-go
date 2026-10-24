package entity

// Tenant is an isolated boundary for one exchange (e.g. Binance).
type Tenant struct {
	BaseEntity
	Code   string `gorm:"size:50;not null;uniqueIndex:ux_tenants_code_active,where:is_deleted = false" json:"code"`
	Name   string `gorm:"size:200;not null" json:"name"`
	Slug   string `gorm:"size:100;not null;uniqueIndex:ux_tenants_slug_active,where:is_deleted = false" json:"slug"`
	Status string `gorm:"size:24;not null;default:active;index" json:"status"`
}

func (Tenant) TableName() string {
	return "tenants"
}
