package entity

import "github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts/brokerv1"

// The inbound contract lives in pkg/core/contracts/brokerv1 so the broker
// simulator produces exactly what broker-svc consumes. Aliases keep the
// broker-svc code reading in its own vocabulary.

const (
	SchemaVersion      = brokerv1.SchemaVersion
	EventClientUpsert  = brokerv1.EventClientUpsert
	EventAccountUpsert = brokerv1.EventAccountUpsert
	EventTradeClosed   = brokerv1.EventTradeClosed

	PlatformMT4           = brokerv1.PlatformMT4
	PlatformMT5           = brokerv1.PlatformMT5
	AccountTypeStandard   = brokerv1.AccountTypeStandard
	AccountTypeCent       = brokerv1.AccountTypeCent
	AccountStatusActive   = brokerv1.AccountStatusActive
	AccountStatusArchived = brokerv1.AccountStatusArchived

	MaxWebhookEvents  = brokerv1.MaxWebhookEvents
	MaxStatementLines = brokerv1.MaxStatementLines
)

type (
	ClientUpsert    = brokerv1.ClientUpsert
	AccountUpsert   = brokerv1.AccountUpsert
	TradeLine       = brokerv1.TradeLine
	ClawbackLine    = brokerv1.ClawbackLine
	WebhookEnvelope = brokerv1.WebhookEnvelope
	WebhookEvent    = brokerv1.WebhookEvent
	Statement       = brokerv1.Statement
	StatementTotals = brokerv1.StatementTotals
)

var (
	AccountTypeFor = brokerv1.AccountTypeFor
	ToUsd          = brokerv1.ToUsd
)

// BrokerHealthResponse represents health check status of broker-svc.
type BrokerHealthResponse struct {
	Service   string `json:"service" example:"broker-svc"`
	Status    string `json:"status" example:"UP"`
	Timestamp string `json:"timestamp" example:"2026-11-01T15:00:00Z"`
}

