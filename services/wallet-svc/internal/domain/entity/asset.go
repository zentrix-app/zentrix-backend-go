package entity

// Asset is an optional coin label copied from the venue, e.g. BTC, USDT.
type Asset struct {
	BaseEntity
	Code      string `gorm:"size:32;not null;uniqueIndex:ux_assets_code_active,where:is_deleted = false" json:"code"`
	Name      string `gorm:"size:100;not null" json:"name"`
	AssetType string `gorm:"column:asset_type;size:24;not null;index" json:"asset_type"`
	Precision uint8  `gorm:"not null;default:8" json:"precision"`
	IsActive  bool   `gorm:"not null;default:true;index" json:"is_active"`
}

func (Asset) TableName() string {
	return "assets"
}
