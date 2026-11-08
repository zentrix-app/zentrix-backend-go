package dto

// SetR1Request represents agreement rate from F0 to F1.
type SetR1Request struct {
	TenantID       string `json:"tenant_id" example:"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`
	F0TenantUserID string `json:"f0_tenant_user_id" example:"f0-uuid"`
	F1TenantUserID string `json:"f1_tenant_user_id" example:"f1-uuid"`
	Rate           string `json:"rate" example:"70.00"`
}

// SetR2Request represents agreement rate from F1 to F2.
type SetR2Request struct {
	TenantID       string `json:"tenant_id" example:"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`
	F1TenantUserID string `json:"f1_tenant_user_id" example:"f1-uuid"`
	Rate           string `json:"rate" example:"40.00"`
}
