package entity

import (
	"time"

	"github.com/google/uuid"
)

// Tenant is a broker (Exness, XM...) with its own OIDC SSO configuration.
type Tenant struct {
	ID                 uuid.UUID `gorm:"type:uuid;primaryKey" json:"id"`
	Code               string    `gorm:"size:50;not null" json:"code"`
	Name               string    `gorm:"size:200;not null" json:"name"`
	Status             string    `gorm:"size:24;not null" json:"status"`
	SsoIssuer          string    `gorm:"column:sso_issuer;size:255;not null" json:"-"`
	SsoClientID        string    `gorm:"column:sso_client_id;size:255;not null" json:"-"`
	SsoClientSecretEnc string    `gorm:"column:sso_client_secret_enc;type:text;not null" json:"-"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

func (Tenant) TableName() string {
	return "tenants"
}

// TenantUser maps a broker identity (tenant + OIDC "sub") to a Zentrix user.
// auth-svc only reads it to identify logins and creates the unlinked F2
// membership on first login; the tree itself is managed by wallet-svc.
type TenantUser struct {
	ID               uuid.UUID `gorm:"type:uuid;primaryKey" json:"id"`
	TenantID         uuid.UUID `gorm:"type:uuid;not null" json:"tenant_id"`
	UserID           uint64    `gorm:"not null" json:"user_id"`
	ExternalUserUUID string    `gorm:"column:external_user_uuid;size:100;not null" json:"external_user_uuid"`
	Role             string    `gorm:"size:4;not null" json:"role"`
	TreePath         string    `gorm:"column:tree_path;size:500;not null" json:"-"`
	Status           string    `gorm:"size:24;not null" json:"status"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func (TenantUser) TableName() string {
	return "tenant_users"
}
