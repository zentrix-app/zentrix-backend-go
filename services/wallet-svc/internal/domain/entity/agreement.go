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
	ID                 uuid.UUID       `gorm:"type:uuid;primaryKey" json:"id"`
	TenantID           uuid.UUID       `gorm:"type:uuid;not null;index" json:"tenant_id"`
	ParentTenantUserID uuid.UUID       `gorm:"type:uuid;not null;index" json:"parent_tenant_user_id"`
	ChildTenantUserID  *uuid.UUID      `gorm:"type:uuid;index" json:"child_tenant_user_id,omitempty"`
	Rate               decimal.Decimal `gorm:"type:numeric(5,2);not null" json:"rate"`
	EffectiveFrom      time.Time       `gorm:"not null;index" json:"effective_from"`
	EffectiveTo        *time.Time      `gorm:"index" json:"effective_to,omitempty"`
	CreatedBy          uuid.UUID       `gorm:"type:uuid;not null" json:"created_by"`
	CreatedAt          time.Time       `gorm:"not null;autoCreateTime" json:"created_at"`
}

func (CommissionAgreement) TableName() string {
	return "commission_agreements"
}
