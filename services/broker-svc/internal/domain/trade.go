package domain

import (
	"time"

	"github.com/google/uuid"
)

// TradingAccount maps a broker account number to its owner. Owner fields are
// nil until known: ExternalClientID comes from ACCOUNT_UPSERT, TenantUserID once
// that client has a Zentrix membership (tenant_users.external_user_uuid).
type TradingAccount struct {
	ID               uuid.UUID  `gorm:"type:uuid;primaryKey" json:"id"`
	TenantID         uuid.UUID  `gorm:"type:uuid;not null" json:"tenant_id"`
	TenantUserID     *uuid.UUID `gorm:"type:uuid" json:"tenant_user_id,omitempty"`
	ExternalClientID *string    `gorm:"size:100" json:"external_client_id,omitempty"`
	AccountNumber    string     `gorm:"size:50;not null" json:"account_number"`
	Platform         *string    `gorm:"size:8" json:"platform,omitempty"`
	AccountType      string     `gorm:"size:16;not null" json:"account_type"`
	Currency         string     `gorm:"size:8;not null" json:"currency"`
	Status           string     `gorm:"size:24;not null" json:"status"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

func (TradingAccount) TableName() string { return "trading_accounts" }

// BrokerClient is what the broker reports about a client (CLIENT_UPSERT).
type BrokerClient struct {
	TenantID         uuid.UUID `gorm:"type:uuid;primaryKey" json:"tenant_id"`
	ExternalClientID string    `gorm:"primaryKey;size:100" json:"client_id"`
	IsPartner        bool      `gorm:"not null" json:"is_partner"`
	PartnerCode      *string   `gorm:"size:100" json:"partner_code,omitempty"`
	ReportedAt       time.Time `gorm:"not null" json:"reported_at"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func (BrokerClient) TableName() string { return "broker_clients" }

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
	ID            uuid.UUID `gorm:"type:uuid;primaryKey" json:"id"`
	TenantID      uuid.UUID `gorm:"type:uuid;not null" json:"tenant_id"`
	StatementDate string    `gorm:"type:date;not null" json:"statement_date"`
	Source        string    `gorm:"size:16;not null" json:"source"`
	Status        string    `gorm:"size:16;not null" json:"status"`
	LinesTotal    int       `gorm:"not null" json:"lines_total"`
	LinesAccepted int       `gorm:"not null" json:"lines_accepted"`
	LinesRejected int       `gorm:"not null" json:"lines_rejected"`
	Error         *string   `json:"error,omitempty"`
	ReceivedAt    time.Time `gorm:"not null" json:"received_at"`
}

func (StatementRecord) TableName() string { return "broker_statements" }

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
