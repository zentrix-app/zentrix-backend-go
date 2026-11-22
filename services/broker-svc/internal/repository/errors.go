package repository

import "errors"

// ErrTradingAccountNotFound is returned when an update targets a missing account row.
var ErrTradingAccountNotFound = errors.New("trading account not found")

// rowScanner abstracts pgx.Row and pgx.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}
