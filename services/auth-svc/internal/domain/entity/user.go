package entity

import (
	"time"

	"github.com/google/uuid"
)

// User represents a trader or IB logging in via Tenant SSO. Users do not have passwords.
type User struct {
	ID            uint64     `gorm:"primaryKey;autoIncrement" json:"id"`
	Name          string     `gorm:"size:200;not null;default:''" json:"name"`
	Email         string     `gorm:"size:255;not null;uniqueIndex:ux_users_email" json:"email"`
	EmailVerified bool       `gorm:"not null;default:false" json:"email_verified"`
	Status        string     `gorm:"size:24;not null;default:'ACTIVE'" json:"status"`
	LastLoginAt   *time.Time `gorm:"type:timestamptz" json:"last_login_at,omitempty"`
	CreatedAt     time.Time  `gorm:"type:timestamptz;not null;autoCreateTime" json:"created_at"`
	UpdatedAt     time.Time  `gorm:"type:timestamptz;not null;autoUpdateTime" json:"updated_at"`
}

func (User) TableName() string {
	return "users"
}

// Admin represents an internal operator/super admin authenticated via email + bcrypt + 2FA TOTP.
type Admin struct {
	ID            uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	Email         string     `gorm:"size:255;not null;uniqueIndex:ux_admins_email" json:"email"`
	PasswordHash  string     `gorm:"column:password_hash;size:255;not null" json:"-"`
	TotpSecretEnc string     `gorm:"column:totp_secret_enc;type:text;not null;default:''" json:"-"`
	Role          string     `gorm:"size:24;not null;default:'OPERATOR'" json:"role"`
	Status        string     `gorm:"size:24;not null;default:'ACTIVE'" json:"status"`
	LastLoginAt   *time.Time `gorm:"type:timestamptz" json:"last_login_at,omitempty"`
	CreatedAt     time.Time  `gorm:"type:timestamptz;not null;autoCreateTime" json:"created_at"`
	UpdatedAt     time.Time  `gorm:"type:timestamptz;not null;autoUpdateTime" json:"updated_at"`
}

func (Admin) TableName() string {
	return "admins"
}
