package dto

// RequestWithdrawalRequest represents payload to request a USDT BEP-20 withdrawal.
type RequestWithdrawalRequest struct {
	TenantID       string `json:"tenant_id" example:"9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d"`
	TenantUserID   string `json:"tenant_user_id" example:"c2d3e4f5-a1b2-c3d4-e5f6-a7b8c9d0e1f2"`
	UserWalletID   string `json:"user_wallet_id" example:"user-wallet-uuid"`
	Amount         string `json:"amount" example:"100.000000"`
	IdempotencyKey string `json:"idempotency_key" example:"req-wd-001"`
	WalletAddress  string `json:"wallet_address" example:"0x71C826A8FB72A3163cd028615A807a909D3E90bE"`
}

// ConfirmWithdrawalRequest represents on-chain confirmation details.
type ConfirmWithdrawalRequest struct {
	BlockNumber int64  `json:"block_number" example:"38192011"`
	TxHash      string `json:"tx_hash" example:"0xabc123...def"`
}

// FailWithdrawalRequest represents failure reason to refund withdrawal amount.
type FailWithdrawalRequest struct {
	Reason string `json:"reason" example:"Gas price spike / onchain revert"`
}
