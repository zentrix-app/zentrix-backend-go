package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
)

const (
	queryTradingAccountFindByNumber = `
		SELECT id, tenant_id, tenant_user_id, external_client_id, account_number,
		       platform, account_type, currency, status, created_at, updated_at
		FROM trading_accounts
		WHERE tenant_id = $1 AND account_number = $2
	`

	// NO KEY: does not block FK inserts into transactions (KEY SHARE) from wallet-svc.
	queryTradingAccountFindByNumberForUpdate = queryTradingAccountFindByNumber + ` FOR NO KEY UPDATE`

	// DO UPDATE (not DO NOTHING) so RETURNING yields the existing row and, in a transaction, locks it.
	queryTradingAccountInsertIfAbsent = `
		INSERT INTO trading_accounts (
			id, tenant_id, tenant_user_id, external_client_id, account_number,
			platform, account_type, currency, status, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (tenant_id, account_number) DO UPDATE SET
			updated_at = trading_accounts.updated_at
		RETURNING id, tenant_id, tenant_user_id, external_client_id, account_number,
		          platform, account_type, currency, status, created_at, updated_at
	`

	queryTradingAccountSave = `
		UPDATE trading_accounts SET
			tenant_user_id = $2,
			external_client_id = $3,
			platform = $4,
			status = $5,
			updated_at = $6
		WHERE id = $1
	`
)

// TradingAccountRepository persists MT4/MT5 trading accounts.
type TradingAccountRepository interface {
	// FindAccount returns nil, nil when the account is unknown.
	FindAccount(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error)
	// FindAccountForUpdate is FindAccount plus a row lock held until the transaction ends.
	FindAccountForUpdate(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error)
	// CreateAccountIfAbsent inserts acc unless the account number exists, and returns the stored row.
	CreateAccountIfAbsent(ctx context.Context, acc *entity.TradingAccount) (*entity.TradingAccount, error)
	// SaveAccount writes the mutable fields; callers hold the row lock.
	SaveAccount(ctx context.Context, acc *entity.TradingAccount) error
}

type tradingAccountRepository struct {
	db database.DBTX
}

func NewTradingAccountRepository(db database.DBTX) TradingAccountRepository {
	return &tradingAccountRepository{db: db}
}

func (r *tradingAccountRepository) FindAccount(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error) {
	return r.find(ctx, queryTradingAccountFindByNumber, tenantID, accountNumber)
}

func (r *tradingAccountRepository) FindAccountForUpdate(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error) {
	return r.find(ctx, queryTradingAccountFindByNumberForUpdate, tenantID, accountNumber)
}

func (r *tradingAccountRepository) find(ctx context.Context, query string, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	acc, err := scanTradingAccount(executor.QueryRow(ctx, query, tenantID, accountNumber))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return acc, err
}

func (r *tradingAccountRepository) CreateAccountIfAbsent(ctx context.Context, acc *entity.TradingAccount) (*entity.TradingAccount, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if acc.ID == uuid.Nil {
		acc.ID = uuid.New()
	}
	now := time.Now().UTC()
	acc.CreatedAt, acc.UpdatedAt = now, now

	return scanTradingAccount(executor.QueryRow(ctx, queryTradingAccountInsertIfAbsent,
		acc.ID,
		acc.TenantID,
		acc.TenantUserID,
		acc.ExternalClientID,
		acc.AccountNumber,
		acc.Platform,
		acc.AccountType,
		acc.Currency,
		acc.Status,
		acc.CreatedAt,
		acc.UpdatedAt,
	))
}

func (r *tradingAccountRepository) SaveAccount(ctx context.Context, acc *entity.TradingAccount) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	acc.UpdatedAt = time.Now().UTC()
	cmd, err := executor.Exec(ctx, queryTradingAccountSave,
		acc.ID,
		acc.TenantUserID,
		acc.ExternalClientID,
		acc.Platform,
		acc.Status,
		acc.UpdatedAt,
	)
	if err != nil {
		return err
	}
	if cmd.RowsAffected() == 0 {
		return ErrTradingAccountNotFound
	}
	return nil
}
