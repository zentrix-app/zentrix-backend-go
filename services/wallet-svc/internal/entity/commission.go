package entity

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

const (
	CommissionStatusPosted   = "POSTED"
	CommissionStatusReversed = "REVERSED"
)

// CommissionTransaction represents a calculated commission slice for F0, F1, or F2.
type CommissionTransaction struct {
	ID                      uuid.UUID        `json:"id"`
	TenantID                uuid.UUID        `json:"tenant_id"`
	TransactionID           uuid.UUID        `json:"transaction_id"`
	BeneficiaryTenantUserID uuid.UUID        `json:"beneficiary_tenant_user_id"`
	Role                    string           `json:"role"`
	R1AgreementID           *uuid.UUID       `json:"r1_agreement_id,omitempty"`
	R2AgreementID           *uuid.UUID       `json:"r2_agreement_id,omitempty"`
	R1Used                  *decimal.Decimal `json:"r1_used,omitempty"`
	R2Used                  *decimal.Decimal `json:"r2_used,omitempty"`
	BaseAmount              decimal.Decimal  `json:"base_amount"`       // P
	CommissionAmount        decimal.Decimal  `json:"commission_amount"` // negative for clawback
	Currency                string           `json:"currency"`
	Status                  string           `json:"status"`
	ReversalOfID            *uuid.UUID       `json:"reversal_of_id,omitempty"`
	Held                    bool             `json:"held"` // still in held_balance, waiting for the broker's payment
	CreatedAt               time.Time        `json:"created_at"`
}
