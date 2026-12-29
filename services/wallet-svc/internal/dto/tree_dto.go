package dto

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

// MemberResponse is a tree node as members see it: no tree path, and a parent only on nodes below the viewer.
type MemberResponse struct {
	ID                 uuid.UUID  `json:"id"`
	TenantID           uuid.UUID  `json:"tenant_id"`
	UserID             uint64     `json:"user_id"`
	ExternalUserUUID   string     `json:"external_user_uuid"`
	Role               string     `json:"role"`
	ParentTenantUserID *uuid.UUID `json:"parent_tenant_user_id,omitempty"`
	LinkedAt           *time.Time `json:"linked_at,omitempty"`
	Status             string     `json:"status"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
	// SignedIn is false for a client the broker placed who never signed in to Zentrix.
	SignedIn        bool             `json:"signed_in"`
	UserName        string           `json:"user_name,omitempty"`
	UserEmail       string           `json:"user_email,omitempty"`
	AccountNumber   string           `json:"account_number,omitempty"`
	RebateRate      *decimal.Decimal `json:"rebate_rate,omitempty"`
	TotalLots       decimal.Decimal  `json:"total_lots"`
	TotalCommission decimal.Decimal  `json:"total_commission"`
	// BranchRebate and ViewerCommission are set only on nodes shown to their F0.
	BranchRebate     *decimal.Decimal `json:"branch_rebate,omitempty"`
	ViewerCommission *decimal.Decimal `json:"viewer_commission,omitempty"`
	// Flow is set only on downline nodes: where the rebate of their trades that paid the viewer went.
	Flow *entity.TradeFlow `json:"flow,omitempty"`
}

// AgentNodeResponse is an F1's own node: rebate_rate is the R2 he gives, received_rate the R1 he gets (null without a deal).
type AgentNodeResponse struct {
	MemberResponse
	ReceivedRate *decimal.Decimal `json:"received_rate"`
}

// RegisterTraderRequest represents payload to register a trader in tenant.
type RegisterTraderRequest struct {
	TenantID     string `json:"tenant_id" example:"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`
	UserID       uint64 `json:"user_id" example:"1002"`
	ExternalUUID string `json:"external_uuid" example:"ext-uuid-1002"`
}

// TreeMeResponse is the caller's own placement in the tenant affiliate tree.
type TreeMeResponse struct {
	TenantID     string  `json:"tenant_id" example:"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`
	TenantUserID string  `json:"tenant_user_id" example:"c2d3e4f5-a1b2-c3d4-e5f6-a7b8c9d0e1f2"`
	Role         string  `json:"role" enums:"F0,F1,F2" example:"F1"`
	LinkedAt     *string `json:"linked_at" example:"2026-10-24T09:30:00Z"`
}
