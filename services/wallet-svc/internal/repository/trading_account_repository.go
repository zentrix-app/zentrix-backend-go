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
	// ClientMemberID is the member with the account's client id while the account has no owner yet.
	ClientMemberID *uuid.UUID
}

type TradingAccountRepository interface {
	// FindOwner returns ErrTradingAccountNotFound when the account is unknown.
	FindOwner(ctx context.Context, id uuid.UUID) (*TradingAccountOwner, error)
	// BindOwner gives an account without an owner to a member.
	BindOwner(ctx context.Context, id, tenantUserID uuid.UUID) error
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
		QueryRow(ctx, `
			SELECT ta.tenant_id, ta.tenant_user_id, tu.id
			FROM trading_accounts ta
			LEFT JOIN tenant_users tu ON ta.tenant_user_id IS NULL AND tu.tenant_id = ta.tenant_id AND tu.external_user_uuid = ta.external_client_id
			WHERE ta.id = $1`, id).
		Scan(&o.TenantID, &o.TenantUserID, &o.ClientMemberID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTradingAccountNotFound
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}

func (r *tradingAccountRepository) BindOwner(ctx context.Context, id, tenantUserID uuid.UUID) error {
	_, err := database.ResolveExecutor(ctx, r.db, nil).
		Exec(ctx, `UPDATE trading_accounts SET tenant_user_id = $2, updated_at = NOW() WHERE id = $1 AND tenant_user_id IS NULL`, id, tenantUserID)
	return err
}
