package repository

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
)

// TradingAccountOwner says which tenant an account belongs to and, once the broker matched it, which member.
type TradingAccountOwner struct {
	TenantID     uuid.UUID
	TenantUserID *uuid.UUID
}

type TradingAccountRepository interface {
	// FindOwner returns ErrTradingAccountNotFound when the account is unknown.
	FindOwner(ctx context.Context, id uuid.UUID) (*TradingAccountOwner, error)
}

type tradingAccountRepository struct {
	db database.DBTX
}

func NewTradingAccountRepository(db database.DBTX) TradingAccountRepository {
	return &tradingAccountRepository{db: db}
}

func (r *tradingAccountRepository) FindOwner(ctx context.Context, id uuid.UUID) (*TradingAccountOwner, error) {
	var o TradingAccountOwner
	err := database.ResolveExecutor(ctx, r.db, nil).
		QueryRow(ctx, `SELECT tenant_id, tenant_user_id FROM trading_accounts WHERE id = $1`, id).
		Scan(&o.TenantID, &o.TenantUserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTradingAccountNotFound
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}
