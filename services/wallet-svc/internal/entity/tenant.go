package entity

import (
	"time"

	"github.com/google/uuid"
)

// Tenant represents a forex broker (e.g. Exness, XM).
type Tenant struct {
	ID                 uuid.UUID `gorm:"type:uuid;primaryKey" json:"id"`
	Code               string    `gorm:"size:50;not null;uniqueIndex:ux_tenants_code" json:"code"`
	Name               string    `gorm:"size:200;not null" json:"name"`
	Status             string    `gorm:"size:24;not null;default:'ACTIVE';index" json:"status"`
	SsoIssuer          string    `gorm:"size:255;not null;default:''" json:"sso_issuer"`
	SsoClientID        string    `gorm:"size:255;not null;default:''" json:"sso_client_id"`
	SsoClientSecretEnc string    `gorm:"type:text;not null;default:''" json:"-"`
	CreatedAt          time.Time `gorm:"not null;autoCreateTime" json:"created_at"`
	UpdatedAt          time.Time `gorm:"not null;autoUpdateTime" json:"updated_at"`
}

func (Tenant) TableName() string {
	return "tenants"
}
