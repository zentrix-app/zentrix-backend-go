package repository

import "errors"

var (
	ErrTenantUserNotFound      = errors.New("tenant user not found")
	ErrAgreementNotFound       = errors.New("commission agreement not found")
	ErrTransactionNotFound     = errors.New("transaction not found")
	ErrTransactionExists       = errors.New("transaction already exists")
	ErrMemberAlreadyPlaced     = errors.New("tenant user already has a place in the tree")
	ErrTradingAccountNotFound  = errors.New("trading account not found")
	ErrWalletNotFound          = errors.New("wallet account not found")
	ErrInsufficientBalance     = errors.New("insufficient available balance")
	ErrNegativeBalanceBlock    = errors.New("negative balance blocks withdrawals")
	ErrWalletFrozen            = errors.New("wallet account is frozen")
	ErrOtpExpired              = errors.New("otp expired or invalid")
	ErrWithdrawalNotFound      = errors.New("withdrawal not found")
	ErrWithdrawalStateConflict = errors.New("withdrawal is no longer in the expected state")
	ErrBalanceInvariant        = errors.New("wallet balance invariant violated")
)

// rowScanner abstracts pgx.Row and pgx.Rows for single-row scanning functions.
type rowScanner interface {
	Scan(dest ...any) error
}
