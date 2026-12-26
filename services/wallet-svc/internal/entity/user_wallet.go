package entity

import (
	"time"

	"github.com/google/uuid"
)

const (
	UserWalletStatusPendingOtp = "PENDING_OTP"
	UserWalletStatusActive     = "ACTIVE"
	UserWalletStatusDisabled   = "DISABLED"

	// OTP policy for payout wallet verification
	OtpValidityDuration  = 15 * time.Minute
	OtpMaxFailedAttempts = 5
	OtpDigits            = 6
	// Limits per member across every address and code, so a new code never buys new guesses.
	OtpResendCooldown    = time.Minute
	OtpLimitWindow       = 24 * time.Hour
	OtpMaxCodesPerWindow = 10
	OtpMaxFailsPerWindow = 10
)

// UserWallet represents an on-chain BEP-20 payout address registered by a trader/IB.
type UserWallet struct {
	ID            uuid.UUID  `json:"id"`
	TenantID      uuid.UUID  `json:"tenant_id"`
	TenantUserID  uuid.UUID  `json:"tenant_user_id"`
	Network       string     `json:"network"`
	WalletAddress string     `json:"wallet_address"` // lowercase 0x...
	Status        string     `json:"status"`
	VerifiedAt    *time.Time `json:"verified_at,omitempty"`
	IsDefault     bool       `json:"is_default"`
	// UsableAt is when withdrawals to a newly added address open; nil means as soon as it is ACTIVE.
	UsableAt  *time.Time `json:"usable_at"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

// WalletOtp represents a hashed OTP for validating wallet registration via email.
type WalletOtp struct {
	ID             uuid.UUID  `json:"id"`
	UserWalletID   uuid.UUID  `json:"user_wallet_id"`
	OtpHash        string     `json:"-"`
	ExpiresAt      time.Time  `json:"expires_at"`      // 15 mins
	FailedAttempts int        `json:"failed_attempts"` // max 5
	UsedAt         *time.Time `json:"used_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}
