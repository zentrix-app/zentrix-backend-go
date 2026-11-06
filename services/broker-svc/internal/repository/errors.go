package repository

import (
	"errors"

	"github.com/jackc/pgx/v5"
)

// domainSentinelError encapsulates a domain error message while preserving the
// causal link to an underlying error (such as pgx.ErrNoRows) for errors.Is matching.
type domainSentinelError struct {
	msg   string
	cause error
}

func (e *domainSentinelError) Error() string {
	return e.msg
}

func (e *domainSentinelError) Unwrap() error {
	return e.cause
}

func (e *domainSentinelError) Is(target error) bool {
	if target == nil {
		return false
	}
	if t, ok := target.(*domainSentinelError); ok {
		return e.msg == t.msg
	}
	return errors.Is(e.cause, target)
}

func wrapSentinel(msg string, cause error) error {
	return &domainSentinelError{msg: msg, cause: cause}
}

// Domain sentinel errors wrapping pgx.ErrNoRows.
var (
	// ErrTradingAccountNotFound is returned when a trading account record does not exist.
	ErrTradingAccountNotFound = wrapSentinel("trading account not found", pgx.ErrNoRows)

	// ErrBrokerClientNotFound is returned when a broker client record does not exist.
	ErrBrokerClientNotFound = wrapSentinel("broker client not found", pgx.ErrNoRows)

	// ErrBrokerStatementNotFound is returned when a broker statement record does not exist.
	ErrBrokerStatementNotFound = wrapSentinel("broker statement not found", pgx.ErrNoRows)

	// ErrTenantUserNotFound is returned when a tenant user membership record does not exist.
	ErrTenantUserNotFound = wrapSentinel("tenant user not found", pgx.ErrNoRows)

	// ErrAccountOwnerConflict is returned when an account update violates the owner invariance.
	ErrAccountOwnerConflict = errors.New("account already belongs to another client")

	// ErrAccountTypeChange is returned when a reported account type/currency differs from what was reported before.
	ErrAccountTypeChange = errors.New("account type/currency differs from what was reported before")

	// ErrOptimisticLockFailed is returned when a concurrent update causes a conflict.
	ErrOptimisticLockFailed = errors.New("trading account concurrent update conflict")
)

// rowScanner abstracts pgx.Row and pgx.Rows for single-row scanning functions.
type rowScanner interface {
	Scan(dest ...any) error
}
