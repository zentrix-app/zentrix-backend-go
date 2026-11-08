package dto

// RegisterPayoutWalletRequest represents payload to register an EVM wallet address.
type RegisterPayoutWalletRequest struct {
	TenantID      string `json:"tenant_id" example:"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`
	TenantUserID  string `json:"tenant_user_id" example:"c2d3e4f5-a1b2-c3d4-e5f6-a7b8c9d0e1f2"`
	WalletAddress string `json:"wallet_address" example:"0x71C826A8FB72A3163cd028615A807a909D3E90bE"`
}

// VerifyPayoutWalletOtpRequest represents payload to verify 15-min OTP for payout wallet.
type VerifyPayoutWalletOtpRequest struct {
	TenantID     string `json:"tenant_id" example:"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`
	TenantUserID string `json:"tenant_user_id" example:"c2d3e4f5-a1b2-c3d4-e5f6-a7b8c9d0e1f2"`
	UserWalletID string `json:"user_wallet_id" example:"wallet-uuid"`
	OtpCode      string `json:"otp_code" example:"123456"`
}

// WalletHealthResponse represents health check status of the wallet service.
type WalletHealthResponse struct {
	Service string `json:"service" example:"wallet-svc"`
	Status  string `json:"status" example:"ready"`
}
