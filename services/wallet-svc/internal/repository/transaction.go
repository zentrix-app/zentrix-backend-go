package repository

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
)

// TransactionManager supplies one transaction-bound context to repositories
// and ports that know how to participate in the same unit of work.
type TransactionManager interface {
	WithinTransaction(ctx context.Context, fn func(context.Context) error) error
}

type pgxTransactionManager struct {
	pool *pgxpool.Pool
}

// NewTransactionManager creates a TransactionManager backed by pgxpool and pkg/core/database.
func NewTransactionManager(pool *pgxpool.Pool) TransactionManager {
	return &pgxTransactionManager{pool: pool}
}

func (m *pgxTransactionManager) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	if m.pool == nil {
		return errors.New("transaction manager: nil pool")
	}
	return database.WithinTransaction(ctx, m.pool, fn)
}
