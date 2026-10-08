package entity

import (
	"time"

	"github.com/google/uuid"
)

// APIClient represents machine-to-machine credentials owned by a tenant.
type APIClient struct {
	BaseEntity
	TenantID   uuid.UUID  `gorm:"type:uuid;not null;index" json:"tenant_id"`
	Name       string     `gorm:"size:100;not null" json:"name"`
	ClientID   string     `gorm:"column:client_id;size:100;not null;uniqueIndex:ux_api_clients_client_id_active,where:is_deleted = false" json:"client_id"`
	SecretHash string     `gorm:"column:secret_hash;size:255;not null" json:"-"`
	Scopes     string     `gorm:"type:jsonb;not null;default:'[]'" json:"scopes"`
	IsActive   bool       `gorm:"not null;default:true;index" json:"is_active"`
	ExpiresAt  *time.Time `gorm:"type:timestamptz" json:"expires_at,omitempty"`
	LastUsedAt *time.Time `gorm:"type:timestamptz" json:"last_used_at,omitempty"`
}

func (APIClient) TableName() string {
	return "api_clients"
}
