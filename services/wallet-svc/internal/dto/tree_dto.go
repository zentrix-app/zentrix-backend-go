package dto

// CreateF0Request represents the payload to register a top-level IB (F0).
type CreateF0Request struct {
	TenantID     string `json:"tenant_id" example:"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`
	UserID       uint64 `json:"user_id" example:"1001"`
	ExternalUUID string `json:"external_uuid" example:"f0-minh"`
	ReferralCode string `json:"referral_code" example:"MINH888"`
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
	TenantID           string  `json:"tenant_id" example:"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`
	TenantUserID       string  `json:"tenant_user_id" example:"c2d3e4f5-a1b2-c3d4-e5f6-a7b8c9d0e1f2"`
	Role               string  `json:"role" enums:"F0,F1,F2" example:"F1"`
	ReferralCode       *string `json:"referral_code" example:"REF-C2D3E4F5"`
	ParentTenantUserID *string `json:"parent_tenant_user_id" example:"a1b2c3d4-e5f6-a7b8-c9d0-e1f2a3b4c5d6"`
	LinkedAt           *string `json:"linked_at" example:"2026-10-24T09:30:00Z"`
}
