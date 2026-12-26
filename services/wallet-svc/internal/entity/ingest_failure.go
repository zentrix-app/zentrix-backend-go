package entity

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

const (
	IngestSourceWallet = "WALLET" // refused by the commission engine; the payload is the broker event

	IngestFailureOpen     = "OPEN"
	IngestFailureResolved = "RESOLVED"
	IngestFailureIgnored  = "IGNORED"
)

// IngestFailure is broker data that was refused and waits for an admin.
type IngestFailure struct {
	ID            uuid.UUID       `json:"id"`
	TenantID      uuid.UUID       `json:"tenant_id"`
	TenantCode    string          `json:"tenant_code"`
	Source        string          `json:"source"`
	Kind          string          `json:"kind"`
	Ref           string          `json:"ref"`
	StatementDate *string         `json:"statement_date"` // YYYY-MM-DD
	Payload       json.RawMessage `json:"-"`
	Reason        string          `json:"reason"`
	Status        string          `json:"status"`
	Attempts      int             `json:"attempts"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
	ResolvedNote  string          `json:"resolved_note"`
}
