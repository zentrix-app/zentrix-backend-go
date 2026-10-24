package entity

import (
	"time"

	"github.com/google/uuid"
)

const (
	UserWalletStatusPendingOtp = "PENDING_OTP"
	UserWalletStatusActive     = "ACTIVE"
	UserWalletStatusDisabled   = "DISABLED"
)

// UserWallet represents an on-chain BEP-20 payout address registered by a trader/IB.
type UserWallet struct {
	ID            uuid.UUID  `gorm:"type:uuid;primaryKey" json:"id"`
	TenantID      uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex:ux_user_wallets_address" json:"tenant_id"`
	TenantUserID  uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex:ux_user_wallets_address;index" json:"tenant_user_id"`
	Network       string     `gorm:"size:16;not null;default:'BEP20';uniqueIndex:ux_user_wallets_address" json:"network"`
	WalletAddress string     `gorm:"size:42;not null;uniqueIndex:ux_user_wallets_address" json:"wallet_address"` // lowercase 0x...
	Status        string     `gorm:"size:16;not null;default:'PENDING_OTP'" json:"status"`
	VerifiedAt    *time.Time `json:"verified_at,omitempty"`
	IsDefault     bool       `gorm:"not null;default:false" json:"is_default"`
	CreatedAt     time.Time  `gorm:"not null;autoCreateTime" json:"created_at"`
	UpdatedAt     time.Time  `gorm:"not null;autoUpdateTime" json:"updated_at"`
}

func (UserWallet) TableName() string {
	return "user_wallets"
}

// WalletOtp represents a hashed OTP for validating wallet registration via email.
type WalletOtp struct {
	ID             uuid.UUID  `gorm:"type:uuid;primaryKey" json:"id"`
	UserWalletID   uuid.UUID  `gorm:"type:uuid;not null;index" json:"user_wallet_id"`
	OtpHash        string     `gorm:"size:255;not null" json:"-"`
	ExpiresAt      time.Time  `gorm:"not null" json:"expires_at"` // 15 mins
	FailedAttempts int        `gorm:"not null;default:0" json:"failed_attempts"`   // max 5
	UsedAt         *time.Time `json:"used_at,omitempty"`
	CreatedAt      time.Time  `gorm:"not null;autoCreateTime" json:"created_at"`
}

func (WalletOtp) TableName() string {
	return "wallet_otps"
}
