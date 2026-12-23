package contracts

import "errors"

// Codes of a refused chain check, returned to API clients as "code"; never rename one.
const (
	ChainTransferPaid        = "transfer_paid"
	ChainTransferCanLand     = "transfer_can_still_land"
	ChainNoPayoutRecord      = "payout_record_missing"
	ChainTransactionFailed   = "transaction_failed"
	ChainTransactionNotFound = "transaction_not_found"
	ChainTransactionNotFinal = "transaction_not_final"
	ChainPaymentMismatch     = "payment_mismatch"
	ChainVaultUnverifiable   = "payout_vault_unverifiable"
)

// ChainCheck is payout-svc's verdict on refunding or confirming a withdrawal in review; an empty Code allows it.
type ChainCheck struct {
	Code   string
	Reason string
	// Overridable is true only when waiting cannot settle the question and nothing disproves the admin.
	Overridable bool
	// Block is where the payment was mined, set when a confirmation is allowed.
	Block int64
	// VaultPaid is the vault's own answer when it could be read, for whoever overrides a confirmation.
	VaultPaid *bool
}

// ErrChainRead marks a check that failed only because the chain could not be read; any other error proves nothing about our own records.
var ErrChainRead = errors.New("cannot read the chain")
