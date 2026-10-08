package entity

import (
	"time"

	"github.com/google/uuid"
)

// CommissionAgreement is one immutable version of an IB rebate agreement
// applied to exchange fills. AgreementKey groups all versions of the same
// logical agreement.
type CommissionAgreement struct {
	ImmutableEntity
	AgreementKey     string     `gorm:"column:agreement_key;size:100;not null;uniqueIndex:ux_commission_agreement_version" json:"agreement_key"`
	Version          int        `gorm:"column:version;not null;uniqueIndex:ux_commission_agreement_version" json:"version"`
	BeneficiaryID    uuid.UUID  `gorm:"column:beneficiary_id;type:uuid;not null;index" json:"beneficiary_id"`
	Currency         string     `gorm:"column:currency;size:16;not null" json:"currency"`
	RateBasisPoints  int64      `gorm:"column:rate_basis_points;not null;default:0" json:"rate_basis_points"`
	FixedAmountMinor int64      `gorm:"column:fixed_amount_minor;not null;default:0" json:"fixed_amount_minor"`
	EffectiveFrom    time.Time  `gorm:"column:effective_from;type:timestamptz;not null;index" json:"effective_from"`
	EffectiveTo      *time.Time `gorm:"column:effective_to;type:timestamptz;index" json:"effective_to,omitempty"`
}

func (CommissionAgreement) TableName() string { return "commission_agreements" }

// CommissionTransaction records an append-only commission calculated for a fill.
type CommissionTransaction struct {
	ImmutableEntity
	AgreementID           uuid.UUID `gorm:"column:agreement_id;type:uuid;not null;uniqueIndex:ux_commission_fill_beneficiary" json:"agreement_id"`
	FillID                string    `gorm:"column:fill_id;size:120;not null;uniqueIndex:ux_commission_fill_beneficiary" json:"fill_id"`
	BeneficiaryID         uuid.UUID `gorm:"column:beneficiary_id;type:uuid;not null;uniqueIndex:ux_commission_fill_beneficiary" json:"beneficiary_id"`
	GrossAmountMinor      int64     `gorm:"column:gross_amount_minor;not null" json:"gross_amount_minor"`
	CommissionAmountMinor int64     `gorm:"column:commission_amount_minor;not null" json:"commission_amount_minor"`
	Currency              string    `gorm:"column:currency;size:16;not null" json:"currency"`
	OccurredAt            time.Time `gorm:"column:occurred_at;type:timestamptz;not null;index" json:"occurred_at"`
}

func (CommissionTransaction) TableName() string { return "commission_transactions" }

// ReconciliationRun summarizes one append-only comparison of recorded
// orders, fills, and commission against the exchange.
type ReconciliationRun struct {
	ImmutableEntity
	Source        string    `gorm:"column:source;size:100;not null" json:"source"`
	AsOf          time.Time `gorm:"column:as_of;type:timestamptz;not null;index" json:"as_of"`
	Status        string    `gorm:"column:status;size:32;not null" json:"status"`
	TotalCount    int       `gorm:"column:total_count;not null" json:"total_count"`
	MatchCount    int       `gorm:"column:match_count;not null" json:"match_count"`
	MismatchCount int       `gorm:"column:mismatch_count;not null" json:"mismatch_count"`
}

func (ReconciliationRun) TableName() string { return "reconciliation_runs" }

// ReconciliationItem is persisted only for a mismatching order/fill/commission pair.
type ReconciliationItem struct {
	ImmutableEntity
	RunID               uuid.UUID `gorm:"column:run_id;type:uuid;not null;index" json:"run_id"`
	AccountID           string    `gorm:"column:account_id;size:100;not null;index" json:"account_id"`
	Currency            string    `gorm:"column:currency;size:16;not null" json:"currency"`
	InternalAmountMinor int64     `gorm:"column:internal_amount_minor;not null" json:"internal_amount_minor"`
	ExternalAmountMinor int64     `gorm:"column:external_amount_minor;not null" json:"external_amount_minor"`
	DifferenceMinor     int64     `gorm:"column:difference_minor;not null" json:"difference_minor"`
	Reason              string    `gorm:"column:reason;size:100;not null" json:"reason"`
}

func (ReconciliationItem) TableName() string { return "reconciliation_items" }
