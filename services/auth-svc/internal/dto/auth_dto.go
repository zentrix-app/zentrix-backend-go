package dto

import (
	"time"

	"github.com/google/uuid"
)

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

// AdminLoginMethod is how admins sign in on this server.
type AdminLoginMethod string

const (
	AdminLoginPassword  AdminLoginMethod = "PASSWORD"
	AdminLoginEmailCode AdminLoginMethod = "EMAIL_CODE"
)

type AdminLoginMethodResponse struct {
	Method AdminLoginMethod `json:"method"`
}

// AdminLoginCodeRequest asks for a one-time code by email.
type AdminLoginCodeRequest struct {
	Email     string `json:"email" validate:"required,email"`
	IPAddress string `json:"-"`
}

// AdminLoginCodeResponse is the same whether or not the address belongs to an admin.
type AdminLoginCodeResponse struct {
	RequestID string `json:"request_id"`
	ExpiresIn int    `json:"expires_in"` // seconds
}

// AdminLoginVerifyRequest trades an emailed code for a session.
type AdminLoginVerifyRequest struct {
	RequestID string `json:"request_id" validate:"required"`
	Code      string `json:"code" validate:"required"`
}

// SSOAuthorizeRequest starts a broker SSO login.
type SSOAuthorizeRequest struct {
	TenantCode  string `json:"tenant_code" validate:"required"`
	RedirectURI string `json:"redirect_uri" validate:"required"`
}

// SSOAuthorizeResponse carries the broker login URL and an opaque, encrypted
// login ticket. The frontend keeps the ticket (e.g. in sessionStorage) and sends
// it back with the code and state on the callback.
type SSOAuthorizeResponse struct {
	AuthorizationURL string `json:"authorization_url"`
	LoginTicket      string `json:"login_ticket"`
}

// SSOLoginRequest is what the frontend received on its redirect_uri from the broker.
// The identity is never taken from the request: it comes from the verified id_token.
type SSOLoginRequest struct {
	TenantCode  string `json:"tenant_code" validate:"required"`
	Code        string `json:"code" validate:"required"`
	State       string `json:"state" validate:"required"`
	LoginTicket string `json:"login_ticket" validate:"required"`
	// Iss is the iss query parameter of the callback, when the broker sent one (RFC 9207).
	Iss string `json:"iss"`
}

// SSOLoginResponse represents JWT tokens issued to a trader / IB logging in via SSO.
type SSOLoginResponse struct {
	Status       bool      `json:"status"`
	UserID       uint64    `json:"user_id"`
	Email        string    `json:"email"`
	TenantID     uuid.UUID `json:"tenant_id"`
	TenantUserID uuid.UUID `json:"tenant_user_id"`
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
}

// RefreshTokenRequest exchanges a refresh token (user or admin) for a new token pair.
type RefreshTokenRequest struct {
	RefreshToken string `json:"refresh_token" validate:"required"`
}

// RefreshTokenResponse is a freshly issued token pair.
type RefreshTokenResponse struct {
	Status       bool   `json:"status"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
}

// LogoutRequest invalidates a refresh token so it cannot be used again.
type LogoutRequest struct {
	RefreshToken string `json:"refresh_token" validate:"required"`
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
	ID            uint64     `json:"id"`
	Email         string     `json:"email"`
	Name          string     `json:"name"`
	EmailVerified bool       `json:"email_verified"`
	Status        string     `json:"status"`
	Role          string     `json:"role,omitempty"`
	TenantID      *uuid.UUID `json:"tenant_id,omitempty"`
	TenantCode    string     `json:"tenant_code,omitempty"`
	TenantName    string     `json:"tenant_name,omitempty"`
	TenantUserID  *uuid.UUID `json:"tenant_user_id,omitempty"`
	LinkedAt      *time.Time `json:"linked_at,omitempty"`
	IsLinked      bool       `json:"is_linked"`
}

// AuthHealthResponse represents health check status of the auth service.
type AuthHealthResponse struct {
	Service string `json:"service" example:"auth-svc"`
	Status  string `json:"status" example:"up"`
}
