package model

import "github.com/google/uuid"

// AdminLoginRequest represents credentials for an internal admin/operator.
type AdminLoginRequest struct {
	Email     string `json:"email" validate:"required,email"`
	Password  string `json:"password" validate:"required"`
	TotpCode  string `json:"totp_code,omitempty"`
	IPAddress string `json:"-"`
	UserAgent string `json:"-"`
}

// AdminLoginResponse represents JWT tokens and role for an authenticated admin.
type AdminLoginResponse struct {
	Status       bool      `json:"status"`
	AdminID      uuid.UUID `json:"admin_id"`
	Role         string    `json:"role"`
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
}

// SSOLoginRequest represents user identity received from a broker's SSO / OIDC callback.
type SSOLoginRequest struct {
	TenantID         uuid.UUID `json:"tenant_id" validate:"required"`
	ExternalUserUUID string    `json:"external_user_uuid" validate:"required"`
	Email            string    `json:"email" validate:"required,email"`
	Name             string    `json:"name"`
	EmailVerified    bool      `json:"email_verified"`
}

// SSOLoginResponse represents JWT tokens issued to a trader / IB logging in via SSO.
type SSOLoginResponse struct {
	Status       bool   `json:"status"`
	UserID       uint64 `json:"user_id"`
	Email        string `json:"email"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
}

// Deprecated: Legacy LoginRequest for backwards compatibility.
type LoginRequest struct {
	Email     string `json:"email" validate:"required,email"`
	Password  string `json:"password" validate:"required"`
	IPAddress string `json:"-"`
	UserAgent string `json:"-"`
}

// Deprecated: Legacy LoginResponse for backwards compatibility.
type LoginResponse struct {
	Status       bool   `json:"status"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
}

type GetProfileResponse struct {
	ID            uint64 `json:"id"`
	Email         string `json:"email"`
	Name          string `json:"name"`
	EmailVerified bool   `json:"email_verified"`
	Status        string `json:"status"`
}
