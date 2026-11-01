package entity

import (
	"time"

	"github.com/google/uuid"
)

// Tenant represents a forex broker (e.g. Exness, XM).
type Tenant struct {
	ID                 uuid.UUID `json:"id"`
	Code               string    `json:"code"`
	Name               string    `json:"name"`
	Status             string    `json:"status"`
	SsoIssuer          string    `json:"sso_issuer"`
	SsoClientID        string    `json:"sso_client_id"`
	SsoClientSecretEnc string    `json:"-"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

func (Tenant) TableName() string {
	return "tenants"
}
