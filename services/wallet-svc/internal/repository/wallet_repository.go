package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

const (
	queryWalletFindByTenantUser = `
		SELECT id, tenant_id, tenant_user_id, currency, available_balance, pending_balance,
		       total_withdrawn, row_version, status, created_at, updated_at
		FROM wallet_accounts
		WHERE tenant_id = $1 AND tenant_user_id = $2 AND currency = $3
		LIMIT 1
	`

	queryWalletInsert = `
		INSERT INTO wallet_accounts (
			id, tenant_id, tenant_user_id, currency, available_balance, pending_balance,
			total_withdrawn, row_version, status, created_at, updated_at
		) VALUES ($1, $2, $3, $4, 0, 0, 0, 1, '` + entity.WalletStatusActive + `', $5, $5)
		ON CONFLICT (tenant_id, tenant_user_id, currency) DO NOTHING
	`

	queryWalletFindByTenantUserForUpdate = `
		SELECT id, tenant_id, tenant_user_id, currency, available_balance, pending_balance,
		       total_withdrawn, row_version, status, created_at, updated_at
		FROM wallet_accounts
		WHERE tenant_id = $1 AND tenant_user_id = $2 AND currency = $3
		FOR UPDATE
		LIMIT 1
	`

	queryWalletAdjustBalances = `
		UPDATE wallet_accounts
		SET available_balance = available_balance + $1,
		    pending_balance = pending_balance + $2,
		    total_withdrawn = total_withdrawn + $3,
		    row_version = row_version + 1,
		    updated_at = $4
		WHERE id = $5
		RETURNING id, tenant_id, tenant_user_id, currency, available_balance, pending_balance,
		          total_withdrawn, row_version, status, created_at, updated_at
	`

	queryWalletApplyAvailableDelta = `
		INSERT INTO wallet_accounts (
			id, tenant_id, tenant_user_id, currency, available_balance, pending_balance,
			total_withdrawn, row_version, status, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, 0, 0, 1, '` + entity.WalletStatusActive + `', $6, $6)
		ON CONFLICT (tenant_id, tenant_user_id, currency) DO UPDATE
		SET available_balance = wallet_accounts.available_balance + EXCLUDED.available_balance,
		    row_version = wallet_accounts.row_version + 1,
		    updated_at = EXCLUDED.updated_at
		RETURNING id, tenant_id, tenant_user_id, currency, available_balance, pending_balance,
		          total_withdrawn, row_version, status, created_at, updated_at
	`

	queryWalletLedgerCreate = `
		INSERT INTO wallet_ledgers (
			id, tenant_id, wallet_account_id, type, amount, available_before, available_after,
			pending_before, pending_after, reference_type, reference_id, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING created_at
	`

	queryWalletLedgerList = `
		SELECT id, tenant_id, wallet_account_id, type, amount, available_before, available_after,
		       pending_before, pending_after, reference_type, reference_id, created_at
		FROM wallet_ledgers
		WHERE wallet_account_id = $1
		ORDER BY created_at ASC
		LIMIT $2 OFFSET $3
	`
)

func scanWalletAccount(s rowScanner) (*entity.WalletAccount, error) {
	var wallet entity.WalletAccount
	if err := s.Scan(
		&wallet.ID,
		&wallet.TenantID,
		&wallet.TenantUserID,
		&wallet.Currency,
		&wallet.AvailableBalance,
		&wallet.PendingBalance,
		&wallet.TotalWithdrawn,
		&wallet.RowVersion,
		&wallet.Status,
		&wallet.CreatedAt,
		&wallet.UpdatedAt,
	); err != nil {
		return nil, err
	}
	return &wallet, nil
}

type WalletRepository interface {
	FindByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error)
	GetOrCreate(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error)
	GetOrCreateForUpdate(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error)
	// AdjustBalances atomically adds the deltas and returns the updated row (ErrBalanceInvariant if pending/withdrawn < 0).
	AdjustBalances(ctx context.Context, walletID uuid.UUID, availDelta, pendDelta, withDelta decimal.Decimal) (*entity.WalletAccount, error)
	// ApplyAvailableDelta upserts the wallet and adds delta to available_balance in one statement.
	ApplyAvailableDelta(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string, delta decimal.Decimal) (*entity.WalletAccount, error)
	CreateLedger(ctx context.Context, ledger *entity.WalletLedger) error
	ListLedgers(ctx context.Context, walletAccountID uuid.UUID, limit, offset int) ([]entity.WalletLedger, error)
}

type walletRepository struct {
	db database.DBTX
}

func NewWalletRepository(db database.DBTX) WalletRepository {
	return &walletRepository{db: db}
}

func (r *walletRepository) FindByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	wallet, err := scanWalletAccount(executor.QueryRow(ctx, queryWalletFindByTenantUser, tenantID, tenantUserID, currency))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrWalletNotFound
		}
		return nil, err
	}
	return wallet, nil
}

func (r *walletRepository) GetOrCreate(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	id := uuid.New()
	now := time.Now().UTC()

	if _, err := executor.Exec(ctx, queryWalletInsert, id, tenantID, tenantUserID, currency, now); err != nil {
		return nil, err
	}

	return r.FindByTenantUser(ctx, tenantID, tenantUserID, currency)
}

func (r *walletRepository) GetOrCreateForUpdate(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	id := uuid.New()
	now := time.Now().UTC()

	if _, err := executor.Exec(ctx, queryWalletInsert, id, tenantID, tenantUserID, currency, now); err != nil {
		return nil, err
	}

	wallet, err := scanWalletAccount(executor.QueryRow(ctx, queryWalletFindByTenantUserForUpdate, tenantID, tenantUserID, currency))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrWalletNotFound
		}
		return nil, err
	}
	return wallet, nil
}

func (r *walletRepository) AdjustBalances(
	ctx context.Context,
	walletID uuid.UUID,
	availDelta, pendDelta, withDelta decimal.Decimal,
) (*entity.WalletAccount, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	updated, err := scanWalletAccount(executor.QueryRow(ctx, queryWalletAdjustBalances, availDelta, pendDelta, withDelta, time.Now().UTC(), walletID))
	if err != nil {
		return nil, mapWalletWriteError(err)
	}
	return updated, nil
}

func (r *walletRepository) ApplyAvailableDelta(
	ctx context.Context,
	tenantID, tenantUserID uuid.UUID,
	currency string,
	delta decimal.Decimal,
) (*entity.WalletAccount, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	updated, err := scanWalletAccount(executor.QueryRow(ctx, queryWalletApplyAvailableDelta,
		uuid.New(), tenantID, tenantUserID, currency, delta, time.Now().UTC()))
	if err != nil {
		return nil, mapWalletWriteError(err)
	}
	return updated, nil
}

// mapWalletWriteError maps pgx errors to sentinels; the CHECK constraints enforce non-negative pending/withdrawn.
func mapWalletWriteError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrWalletNotFound
	}
	if database.IsCheckViolation(err) {
		return ErrBalanceInvariant
	}
	return err
}

func (r *walletRepository) CreateLedger(ctx context.Context, ledger *entity.WalletLedger) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if ledger.ID == uuid.Nil {
		ledger.ID = uuid.New()
	}
	if ledger.CreatedAt.IsZero() {
		ledger.CreatedAt = time.Now().UTC()
	}

	return executor.QueryRow(ctx, queryWalletLedgerCreate,
		ledger.ID,
		ledger.TenantID,
		ledger.WalletAccountID,
		ledger.Type,
		ledger.Amount,
		ledger.AvailableBefore,
		ledger.AvailableAfter,
		ledger.PendingBefore,
		ledger.PendingAfter,
		ledger.ReferenceType,
		ledger.ReferenceID,
		ledger.CreatedAt,
	).Scan(&ledger.CreatedAt)
}

func (r *walletRepository) ListLedgers(ctx context.Context, walletAccountID uuid.UUID, limit, offset int) ([]entity.WalletLedger, error) {
	if limit <= 0 {
		limit = 50
	} else if limit > 100 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	executor := database.ResolveExecutor(ctx, r.db, nil)
	rows, err := executor.Query(ctx, queryWalletLedgerList, walletAccountID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var ledgers []entity.WalletLedger
	for rows.Next() {
		var l entity.WalletLedger
		if err := rows.Scan(
			&l.ID,
			&l.TenantID,
			&l.WalletAccountID,
			&l.Type,
			&l.Amount,
			&l.AvailableBefore,
			&l.AvailableAfter,
			&l.PendingBefore,
			&l.PendingAfter,
			&l.ReferenceType,
			&l.ReferenceID,
			&l.CreatedAt,
		); err != nil {
			return nil, err
		}
		ledgers = append(ledgers, l)
	}
	return ledgers, rows.Err()
}

