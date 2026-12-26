package dto

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// MemberResponse is a tree node as members see it: no tree path, and a parent only on nodes below the viewer.
type MemberResponse struct {
	ID                 uuid.UUID        `json:"id"`
	TenantID           uuid.UUID        `json:"tenant_id"`
	UserID             uint64           `json:"user_id"`
	ExternalUserUUID   string           `json:"external_user_uuid"`
	Role               string           `json:"role"`
	ReferralCode       *string          `json:"referral_code,omitempty"`
	ParentTenantUserID *uuid.UUID       `json:"parent_tenant_user_id,omitempty"`
	LinkedAt           *time.Time       `json:"linked_at,omitempty"`
	Status             string           `json:"status"`
	CreatedAt          time.Time        `json:"created_at"`
	UpdatedAt          time.Time        `json:"updated_at"`
	UserName           string           `json:"user_name,omitempty"`
	UserEmail          string           `json:"user_email,omitempty"`
	AccountNumber      string           `json:"account_number,omitempty"`
	RebateRate         *decimal.Decimal `json:"rebate_rate,omitempty"`
	TotalLots          decimal.Decimal  `json:"total_lots"`
	TotalCommission    decimal.Decimal  `json:"total_commission"`
	// BranchRebate and ViewerCommission are set only on nodes shown to their F0.
	BranchRebate     *decimal.Decimal `json:"branch_rebate,omitempty"`
	ViewerCommission *decimal.Decimal `json:"viewer_commission,omitempty"`
}

// CreateF0Request represents the payload to register a top-level IB (F0).
type CreateF0Request struct {
	TenantID     string `json:"tenant_id" example:"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`
	UserID       uint64 `json:"user_id" example:"1001"`
	ExternalUUID string `json:"external_uuid" example:"f0-minh"`
	ReferralCode string `json:"referral_code" example:"MINH888"`
}

// MoveBranchRequest moves every F2 of one F1 under another F1 of the same tenant.
type MoveBranchRequest struct {
	TenantID string `json:"tenant_id" example:"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`
	FromF1ID string `json:"from_f1_id" example:"c2d3e4f5-a1b2-c3d4-e5f6-a7b8c9d0e1f2"`
	ToF1ID   string `json:"to_f1_id" example:"d3e4f5a1-b2c3-d4e5-f6a7-b8c9d0e1f2a3"`
	Reason   string `json:"reason" example:"F1 stopped working with us"`
}

type MoveBranchResponse struct {
	Moved int `json:"moved" example:"12"`
}

// ReplaceF0Request names the tenant's new F0; an empty referral_code takes over the old one's.
type ReplaceF0Request struct {
	TenantID     string `json:"tenant_id" example:"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`
	NewUserID    uint64 `json:"new_user_id" example:"1002"`
	ExternalUUID string `json:"external_uuid" example:"f0-lan"`
	ReferralCode string `json:"referral_code" example:"LAN888"`
	Reason       string `json:"reason" example:"Contract with the old master IB ended"`
}

// RegisterTraderRequest represents payload to register a trader in tenant.
type RegisterTraderRequest struct {
	TenantID     string `json:"tenant_id" example:"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`
	UserID       uint64 `json:"user_id" example:"1002"`
	ExternalUUID string `json:"external_uuid" example:"ext-uuid-1002"`
}

// LinkReferralRequest represents payload to bind a user to an upline via referral code.
type LinkReferralRequest struct {
	TenantID     string `json:"tenant_id" example:"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`
	TenantUserID string `json:"tenant_user_id" example:"c2d3e4f5-a1b2-c3d4-e5f6-a7b8c9d0e1f2"`
	ReferralCode string `json:"referral_code" example:"MINH888"`
}

// TreeMeResponse is the caller's own placement in the tenant affiliate tree.
type TreeMeResponse struct {
	TenantID     string  `json:"tenant_id" example:"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`
	TenantUserID string  `json:"tenant_user_id" example:"c2d3e4f5-a1b2-c3d4-e5f6-a7b8c9d0e1f2"`
	Role         string  `json:"role" enums:"F0,F1,F2" example:"F1"`
	ReferralCode *string `json:"referral_code" example:"REF-C2D3E4F5"`
	LinkedAt     *string `json:"linked_at" example:"2026-10-24T09:30:00Z"`
}
