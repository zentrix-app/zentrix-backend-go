package entity

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// CommissionAgreement represents a rate contract (R1 or R2) with effective time window.
// R1 (F0 -> F1): ParentTenantUserID = F0, ChildTenantUserID = specific F1.
// R2 (F1 -> F2): ParentTenantUserID = F1, ChildTenantUserID = nil (applies to all F2s of F1).
type CommissionAgreement struct {
	ID                 uuid.UUID       `json:"id"`
	TenantID           uuid.UUID       `json:"tenant_id"`
	ParentTenantUserID uuid.UUID       `json:"parent_tenant_user_id"`
	ChildTenantUserID  *uuid.UUID      `json:"child_tenant_user_id,omitempty"`
	Rate               decimal.Decimal `json:"rate"`
	EffectiveFrom      time.Time       `json:"effective_from"`
	EffectiveTo        *time.Time      `json:"effective_to,omitempty"`
	CreatedBy          uuid.UUID       `json:"created_by"`
	CreatedAt          time.Time       `json:"created_at"`
}

func (CommissionAgreement) TableName() string {
	return "commission_agreements"
}
