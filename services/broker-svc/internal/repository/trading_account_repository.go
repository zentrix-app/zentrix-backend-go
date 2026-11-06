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

// SQL query constants for trading accounts.
const (
	queryTradingAccountFindByNumber = `
		SELECT id, tenant_id, tenant_user_id, external_client_id, account_number,
		       platform, account_type, currency, status, created_at, updated_at
		FROM trading_accounts
		WHERE tenant_id = $1 AND account_number = $2
		LIMIT 1
	`

	queryTradingAccountFindByNumberForUpdate = `
		SELECT id, tenant_id, tenant_user_id, external_client_id, account_number,
		       platform, account_type, currency, status, created_at, updated_at
		FROM trading_accounts
		WHERE tenant_id = $1 AND account_number = $2
		FOR UPDATE
		LIMIT 1
	`

	queryTradingAccountFindByID = `
		SELECT id, tenant_id, tenant_user_id, external_client_id, account_number,
		       platform, account_type, currency, status, created_at, updated_at
		FROM trading_accounts
		WHERE id = $1
		LIMIT 1
	`

	queryTradingAccountInsertAtomic = `
		INSERT INTO trading_accounts (
			id, tenant_id, tenant_user_id, external_client_id, account_number,
			platform, account_type, currency, status, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (tenant_id, account_number) DO UPDATE SET
			updated_at = trading_accounts.updated_at
		RETURNING id, tenant_id, tenant_user_id, external_client_id, account_number,
		          platform, account_type, currency, status, created_at, updated_at
	`

	queryTradingAccountSaveAtomic = `
		UPDATE trading_accounts SET
			tenant_user_id = COALESCE($2, tenant_user_id),
			external_client_id = COALESCE($3, external_client_id),
			platform = COALESCE($4, platform),
			status = $5,
			updated_at = $6
		WHERE id = $1
		  AND (external_client_id IS NULL OR $3 IS NULL OR external_client_id = $3)
		  AND (tenant_user_id IS NULL OR $2 IS NULL OR tenant_user_id = $2)
	`
)

// TradingAccountRepository manages MT4/MT5 trading account persistence and locking.
type TradingAccountRepository interface {
	// FindAccount returns (nil, nil) when the account is unknown (conforming to service.Store contract).
	FindAccount(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error)
	// FindAccountForUpdate acquires a row-level lock (FOR UPDATE) within the current transaction.
	FindAccountForUpdate(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error)
	// FindByID returns the account or ErrTradingAccountNotFound.
	FindByID(ctx context.Context, id uuid.UUID) (*entity.TradingAccount, error)
	// CreateAccountIfAbsent safely inserts acc if absent, or returns the existing row atomically.
	CreateAccountIfAbsent(ctx context.Context, acc *entity.TradingAccount) (*entity.TradingAccount, error)
	// SaveAccount updates mutable fields on an existing trading account.
	SaveAccount(ctx context.Context, acc *entity.TradingAccount) error
	// SaveAccountAtomic updates account fields guarding against owner reassignment.
	SaveAccountAtomic(ctx context.Context, acc *entity.TradingAccount) error
}

type tradingAccountRepository struct {
	db database.DBTX
}

// NewTradingAccountRepository creates a new TradingAccountRepository instance.
func NewTradingAccountRepository(db database.DBTX) TradingAccountRepository {
	return &tradingAccountRepository{db: db}
}

func (r *tradingAccountRepository) FindAccount(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	acc, err := scanTradingAccount(executor.QueryRow(ctx, queryTradingAccountFindByNumber, tenantID, accountNumber))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, ErrTradingAccountNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return acc, nil
}

func (r *tradingAccountRepository) FindAccountForUpdate(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	acc, err := scanTradingAccount(executor.QueryRow(ctx, queryTradingAccountFindByNumberForUpdate, tenantID, accountNumber))
	if err != nil {
		return nil, err
	}
	return acc, nil
}

func (r *tradingAccountRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.TradingAccount, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	return scanTradingAccount(executor.QueryRow(ctx, queryTradingAccountFindByID, id))
}

func (r *tradingAccountRepository) CreateAccountIfAbsent(ctx context.Context, acc *entity.TradingAccount) (*entity.TradingAccount, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if acc.ID == uuid.Nil {
		acc.ID = uuid.New()
	}
	now := time.Now().UTC()
	acc.CreatedAt, acc.UpdatedAt = now, now

	return scanTradingAccount(executor.QueryRow(ctx, queryTradingAccountInsertAtomic,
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
	return r.SaveAccountAtomic(ctx, acc)
}

func (r *tradingAccountRepository) SaveAccountAtomic(ctx context.Context, acc *entity.TradingAccount) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	acc.UpdatedAt = time.Now().UTC()
	cmd, err := executor.Exec(ctx, queryTradingAccountSaveAtomic,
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
		current, err := r.FindByID(ctx, acc.ID)
		if err != nil {
			return err
		}
		if current.ExternalClientID != nil && acc.ExternalClientID != nil && *current.ExternalClientID != *acc.ExternalClientID {
			return ErrAccountOwnerConflict
		}
		if current.TenantUserID != nil && acc.TenantUserID != nil && *current.TenantUserID != *acc.TenantUserID {
			return ErrAccountOwnerConflict
		}
		return ErrOptimisticLockFailed
	}
	return nil
}
