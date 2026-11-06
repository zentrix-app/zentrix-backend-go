package entity

import (
	"time"

	"github.com/google/uuid"
)

// TradingAccount maps a broker account number to its owner. Owner fields are
// nil until known: ExternalClientID comes from ACCOUNT_UPSERT, TenantUserID once
// that client has a Zentrix membership (tenant_users.external_user_uuid).
type TradingAccount struct {
	ID               uuid.UUID  `json:"id"`
	TenantID         uuid.UUID  `json:"tenant_id"`
	TenantUserID     *uuid.UUID `json:"tenant_user_id,omitempty"`
	ExternalClientID *string    `json:"external_client_id,omitempty"`
	AccountNumber    string     `json:"account_number"`
	Platform         *string    `json:"platform,omitempty"`
	AccountType      string     `json:"account_type"`
	Currency         string     `json:"currency"`
	Status           string     `json:"status"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// BrokerClient is what the broker reports about a client (CLIENT_UPSERT).
type BrokerClient struct {
	TenantID         uuid.UUID `json:"tenant_id"`
	ExternalClientID string    `json:"client_id"`
	IsPartner        bool      `json:"is_partner"`
	PartnerCode      *string   `json:"partner_code,omitempty"`
	ReportedAt       time.Time `json:"reported_at"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// Statement sources and outcomes.
const (
	StatementSourcePull   = "PULL"
	StatementSourceUpload = "UPLOAD"

	StatementProcessed = "PROCESSED"
	StatementPartial   = "PARTIAL"
	StatementFailed    = "FAILED"
)

// StatementRecord audits one received daily statement.
type StatementRecord struct {
	ID            uuid.UUID `json:"id"`
	TenantID      uuid.UUID `json:"tenant_id"`
	StatementDate string    `json:"statement_date"`
	Source        string    `json:"source"`
	Status        string    `json:"status"`
	LinesTotal    int       `json:"lines_total"`
	LinesAccepted int       `json:"lines_accepted"`
	LinesRejected int       `json:"lines_rejected"`
	Error         *string   `json:"error,omitempty"`
	ReceivedAt    time.Time `json:"received_at"`
}

// PartnerView is a broker-reported partner with its Zentrix membership, if any,
// to help the admin pick the tenant's F0.
type PartnerView struct {
	ClientID     string     `json:"client_id"`
	PartnerCode  *string    `json:"partner_code,omitempty"`
	ReportedAt   time.Time  `json:"reported_at"`
	TenantUserID *uuid.UUID `json:"tenant_user_id,omitempty"`
	UserID       *uint64    `json:"user_id,omitempty"`
	Role         *string    `json:"role,omitempty"`
	Linked       bool       `json:"linked"`
}

// TenantUser represents a tenant user membership record read from tenant_users.
type TenantUser struct {
	ID                 uuid.UUID  `json:"id"`
	TenantID           uuid.UUID  `json:"tenant_id"`
	UserID             uint64     `json:"user_id"`
	ExternalUserUUID   string     `json:"external_user_uuid"`
	Role               string     `json:"role"`
	ReferralCode       *string    `json:"referral_code,omitempty"`
	ParentTenantUserID *uuid.UUID `json:"parent_tenant_user_id,omitempty"`
	TreePath           string     `json:"tree_path"`
	LinkedAt           *time.Time `json:"linked_at,omitempty"`
	Status             string     `json:"status"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

