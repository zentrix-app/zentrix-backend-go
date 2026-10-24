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
	ID                       uuid.UUID        `gorm:"type:uuid;primaryKey" json:"id"`
	TenantID                 uuid.UUID        `gorm:"type:uuid;not null;index" json:"tenant_id"`
	TransactionID            uuid.UUID        `gorm:"type:uuid;not null;index" json:"transaction_id"`
	BeneficiaryTenantUserID  uuid.UUID        `gorm:"type:uuid;not null;index" json:"beneficiary_tenant_user_id"`
	Role                     string           `gorm:"size:4;not null" json:"role"`
	R1AgreementID            *uuid.UUID       `gorm:"type:uuid" json:"r1_agreement_id,omitempty"`
	R2AgreementID            *uuid.UUID       `gorm:"type:uuid" json:"r2_agreement_id,omitempty"`
	R1Used                   *decimal.Decimal `gorm:"type:numeric(5,2)" json:"r1_used,omitempty"`
	R2Used                   *decimal.Decimal `gorm:"type:numeric(5,2)" json:"r2_used,omitempty"`
	BaseAmount               decimal.Decimal  `gorm:"type:numeric(20,6);not null" json:"base_amount"` // P
	CommissionAmount         decimal.Decimal  `gorm:"type:numeric(20,6);not null" json:"commission_amount"` // negative for clawback
	Currency                 string           `gorm:"size:8;not null;default:'USD'" json:"currency"`
	Status                   string           `gorm:"size:16;not null;default:'POSTED'" json:"status"`
	ReversalOfID             *uuid.UUID       `gorm:"type:uuid" json:"reversal_of_id,omitempty"`
	CreatedAt                time.Time        `gorm:"not null;autoCreateTime" json:"created_at"`
}

func (CommissionTransaction) TableName() string {
	return "commission_transactions"
}
