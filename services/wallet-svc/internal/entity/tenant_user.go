package entity

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Roles in Zentrix Affiliate
const (
	RoleF0 = "F0" // Master IB (created by Admin, 1 per broker)
	RoleF1 = "F1" // Tier 1 IB
	RoleF2 = "F2" // Trader (lowest tier)

	// Tree and referral code conventions
	TreePathSeparator     = "/"
	ReferralCodePrefix    = "REF-"
	ReferralCodePrefixLen = 8

	MemberStatusActive    = "ACTIVE"
	MemberStatusSuspended = "SUSPENDED"
)

// TreePosition is where a member stood in the tree at one moment.
type TreePosition struct {
	Role               string
	ParentTenantUserID *uuid.UUID
	LinkedAt           *time.Time
}

// LinkedBy reports whether a trade closed at the given time counts as closed after the link; brokers report whole seconds.
func (p TreePosition) LinkedBy(at time.Time) bool {
	return p.ParentTenantUserID != nil && p.LinkedAt != nil && !at.Before(p.LinkedAt.Truncate(time.Second))
}

// TenantUser represents a user's role and placement in a tenant's affiliate tree.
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

	// ContactEmail is the verified email this broker's SSO reports now; empty means use the user's own email.
	ContactEmail string `json:"-"`

	// Enriched display fields
	UserName      string           `json:"user_name,omitempty"`
	UserEmail     string           `json:"user_email,omitempty"`
	AccountNumber string           `json:"account_number,omitempty"`
	RebateRate    *decimal.Decimal `json:"rebate_rate,omitempty"`
	TotalLots     decimal.Decimal  `json:"total_lots"`
	// BranchLots is TotalLots as an F1 may see it: a trader counts only from its link time on.
	BranchLots      decimal.Decimal `json:"-"`
	TotalCommission decimal.Decimal `json:"total_commission"`
	// BranchCommission is TotalCommission as an F1 may see it, by the same rule as BranchLots.
	BranchCommission decimal.Decimal `json:"-"`
	// BranchRebate and ViewerCommission are set only on nodes shown to their F0.
	BranchRebate     *decimal.Decimal `json:"branch_rebate,omitempty"`
	ViewerCommission *decimal.Decimal `json:"viewer_commission,omitempty"`
}
