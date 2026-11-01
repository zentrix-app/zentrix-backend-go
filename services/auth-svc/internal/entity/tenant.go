package entity

import (
	"time"

	"github.com/google/uuid"
)

// Tenant is a broker (Exness, XM...) with its own OIDC SSO configuration.
type Tenant struct {
	ID                 uuid.UUID `json:"id"`
	Code               string    `json:"code"`
	Name               string    `json:"name"`
	Status             string    `json:"status"`
	SsoIssuer          string    `json:"-"`
	SsoClientID        string    `json:"-"`
	SsoClientSecretEnc string    `json:"-"`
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
	ID               uuid.UUID `json:"id"`
	TenantID         uuid.UUID `json:"tenant_id"`
	UserID           uint64    `json:"user_id"`
	ExternalUserUUID string    `json:"external_user_uuid"`
	Role             string    `json:"role"`
	TreePath         string    `json:"-"`
	Status           string    `json:"status"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func (TenantUser) TableName() string {
	return "tenant_users"
}
