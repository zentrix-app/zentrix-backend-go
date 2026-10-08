package repository

import "context"

// TransactionManager supplies one transaction-bound context to repositories
// and ports that know how to participate in the same unit of work.
type TransactionManager interface {
	WithinTransaction(ctx context.Context, fn func(context.Context) error) error
}
