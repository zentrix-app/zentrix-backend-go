package repository

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
)

type pgxTransactionManager struct {
	pool *pgxpool.Pool
}

// NewTransactionManager creates a TransactionManager backed by pgxpool and pkg/core/database.
func NewTransactionManager(pool *pgxpool.Pool) TransactionManager {
	return &pgxTransactionManager{pool: pool}
}

func (m *pgxTransactionManager) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	if m.pool == nil {
		return fn(ctx)
	}
	return database.WithinTransaction(ctx, m.pool, fn)
}
