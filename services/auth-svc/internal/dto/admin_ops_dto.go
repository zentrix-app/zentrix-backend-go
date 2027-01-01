package dto

import (
	"time"

	"github.com/google/uuid"
)

// CreateTenantRequest creates a broker; it starts SUSPENDED.
type CreateTenantRequest struct {
	Code            string `json:"code"`
	Name            string `json:"name"`
	SSOIssuer       string `json:"sso_issuer"`
	SSOClientID     string `json:"sso_client_id"`
	SSOClientSecret string `json:"sso_client_secret"`
}

// UpdateTenantRequest changes only the fields that are present; an empty sso_client_secret or billing_email removes it.
type UpdateTenantRequest struct {
	Name            *string `json:"name"`
	Status          *string `json:"status"`
	SSOIssuer       *string `json:"sso_issuer"`
	SSOClientID     *string `json:"sso_client_id"`
	SSOClientSecret *string `json:"sso_client_secret"`
	BillingEmail    *string `json:"billing_email"`
}

// TenantSSO never carries the client secret itself.
type TenantSSO struct {
	Issuer    string `json:"issuer"`
	ClientID  string `json:"client_id"`
	HasSecret bool   `json:"has_secret"`
}

type TenantResponse struct {
	ID     uuid.UUID `json:"id"`
	Code   string    `json:"code"`
	Name   string    `json:"name"`
	Status string    `json:"status"`
	SSO    TenantSSO `json:"sso"`
	// BillingEmail receives issued invoices; empty means they are not emailed.
	BillingEmail string    `json:"billing_email"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// ConnectionSSO adds what the broker and the admin need before the first login.
type ConnectionSSO struct {
	TenantSSO
	// RedirectURIs are the callbacks the broker must register for Zentrix.
	RedirectURIs []string `json:"redirect_uris"`
	// RedirectSharedWith lists active tenants on the same callback, which blocks activation; only a SUPER_ADMIN gets it.
	RedirectSharedWith []string `json:"redirect_shared_with"`
}

// SSOCheckResponse is the outcome of one SSO test.
type SSOCheckResponse struct {
	Result string `json:"result" enums:"OK,UNREACHABLE,BAD_DISCOVERY,CLIENT_REJECTED,CLIENT_UNVERIFIED"`
}

type ConnectionWebhook struct {
	URLPath   string `json:"url_path"`
	HasSecret bool   `json:"has_secret"`
}

type ConnectionStatement struct {
	URL      string `json:"url"`
	HasToken bool   `json:"has_token"`
}

// TenantConnectionResponse has a null updated_at until the connection is first saved.
type TenantConnectionResponse struct {
	SSO       ConnectionSSO       `json:"sso"`
	Webhook   ConnectionWebhook   `json:"webhook"`
	Statement ConnectionStatement `json:"statement"`
	Enabled   bool                `json:"enabled"`
	UpdatedAt *time.Time          `json:"updated_at"`
}

// UpdateConnectionRequest changes only the fields that are present; an empty string clears the value.
type UpdateConnectionRequest struct {
	StatementURL   *string `json:"statement_url"`
	StatementToken *string `json:"statement_token"`
	Enabled        *bool   `json:"enabled"`
}

type WebhookSecretResponse struct {
	WebhookSecret string `json:"webhook_secret"`
}

// CurrentAdminResponse reports the effective scope, so all_tenants is true for every SUPER_ADMIN.
type CurrentAdminResponse struct {
	LoginMethod AdminLoginMethod `json:"login_method"`
	ID          uuid.UUID        `json:"id"`
	Email       string           `json:"email"`
	Name        string           `json:"name"`
	Role        string           `json:"role"`
	AllTenants  bool             `json:"all_tenants"`
	TenantIDs   []uuid.UUID      `json:"tenant_ids"`
}

// AdminAccount is an admin as stored, without any credential.
type AdminAccount struct {
	ID               uuid.UUID   `json:"id"`
	Email            string      `json:"email"`
	Name             string      `json:"name"`
	Role             string      `json:"role"`
	Status           string      `json:"status"`
	AllTenants       bool        `json:"all_tenants"`
	TenantIDs        []uuid.UUID `json:"tenant_ids"`
	TwoFactorEnabled bool        `json:"two_factor_enabled"`
	LastLoginAt      *time.Time  `json:"last_login_at"`
}

type CreateAdminRequest struct {
	Email      string      `json:"email"`
	Name       string      `json:"name"`
	Role       string      `json:"role"`
	AllTenants bool        `json:"all_tenants"`
	TenantIDs  []uuid.UUID `json:"tenant_ids"`
}

// UpdateAdminRequest changes only the fields that are present.
type UpdateAdminRequest struct {
	Name       *string      `json:"name"`
	Role       *string      `json:"role"`
	AllTenants *bool        `json:"all_tenants"`
	TenantIDs  *[]uuid.UUID `json:"tenant_ids"`
	Status     *string      `json:"status"`
}

// AdminCredentialsResponse is shown once; the password and TOTP secret are not recoverable later.
type AdminCredentialsResponse struct {
	Admin             AdminAccount `json:"admin"`
	TemporaryPassword string       `json:"temporary_password"`
	TotpURI           string       `json:"totp_uri"`
}

type ChangePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
	TotpCode        string `json:"totp_code"`
}
