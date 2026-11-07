package repository

import "errors"

var (
	// ErrPayoutNotFound indicates that a payout transaction was not found in the repository.
	ErrPayoutNotFound = errors.New("payout transaction not found")
)

// RowScanner abstracts pgx.Row and pgx.Rows for single-row scanning functions.
type RowScanner interface {
	Scan(dest ...any) error
}

// rowScanner is an unexported alias for package internal consistency.
type rowScanner = RowScanner
