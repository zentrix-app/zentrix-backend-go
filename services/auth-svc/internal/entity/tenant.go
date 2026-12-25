package entity

import (
	"time"

	"github.com/google/uuid"
)

// Tenant statuses
const (
	TenantStatusActive    = "ACTIVE"
	TenantStatusSuspended = "SUSPENDED"
	TenantStatusDisabled  = "DISABLED"
)

// Affiliate roles and membership statuses
const (
	RoleF0 = "F0"
	RoleF1 = "F1"
	RoleF2 = "F2"

	TenantUserStatusActive    = "ACTIVE"
	TenantUserStatusSuspended = "SUSPENDED"
	TenantUserStatusDisabled  = "DISABLED"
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
	// SessionsRevokedAt refuses member refresh tokens issued up to that second.
	SessionsRevokedAt *time.Time `json:"-"`
	// BillingEmail receives issued invoices; empty means none.
	BillingEmail string `json:"-"`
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
	DisplayName      string    `json:"-"`
	// ContactEmail is the verified email this tenant's provider reported last, empty until it did.
	ContactEmail string    `json:"-"`
	TreePath     string    `json:"-"`
	Status       string    `json:"status"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// TenantUserProfile contains detailed membership and upline referral information.
type TenantUserProfile struct {
	ID                 uuid.UUID  `json:"id"`
	TenantID           uuid.UUID  `json:"tenant_id"`
	UserID             uint64     `json:"user_id"`
	ExternalUserUUID   string     `json:"external_user_uuid"`
	Role               string     `json:"role"`
	DisplayName        string     `json:"-"`
	ReferralCode       *string    `json:"referral_code,omitempty"`
	ParentTenantUserID *uuid.UUID `json:"parent_tenant_user_id,omitempty"`
	// ParentReferralCode is the code the member typed to join, nil once an admin changed their upline.
	ParentReferralCode *string    `json:"parent_referral_code,omitempty"`
	LinkedAt           *time.Time `json:"linked_at,omitempty"`
}
