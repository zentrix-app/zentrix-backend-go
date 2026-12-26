package entity

import (
	"time"

	"github.com/google/uuid"
)

// User statuses
const (
	UserStatusActive   = "ACTIVE"
	UserStatusLocked   = "LOCKED"
	UserStatusDisabled = "DISABLED"
)

// Admin roles and statuses
const (
	AdminRoleSuperAdmin = "SUPER_ADMIN"
	AdminRoleOperator   = "OPERATOR"
	// AdminRoleTenant is a broker's own read-only account, always limited to named tenants.
	AdminRoleTenant = "TENANT"

	AdminStatusActive   = "ACTIVE"
	AdminStatusDisabled = "DISABLED"
)

// User represents a trader or IB logging in via Tenant SSO. Users do not have passwords.
type User struct {
	ID            uint64     `json:"id"`
	Name          string     `json:"name"`
	Email         string     `json:"email"`
	EmailVerified bool       `json:"email_verified"`
	Status        string     `json:"status"`
	LastLoginAt   *time.Time `json:"last_login_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// Admin represents an internal operator/super admin authenticated via email + bcrypt + 2FA TOTP.
type Admin struct {
	ID            uuid.UUID `json:"id"`
	Email         string    `json:"email"`
	PasswordHash  string    `json:"-"`
	TotpSecretEnc string    `json:"-"`
	Role          string    `json:"role"`
	// SessionsRevokedAt invalidates tokens issued up to that second.
	SessionsRevokedAt *time.Time `json:"-"`
	Status            string     `json:"status"`
	LastLoginAt       *time.Time `json:"last_login_at,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}
