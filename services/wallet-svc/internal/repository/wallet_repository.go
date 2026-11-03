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

type WalletRepository interface {
	FindByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error)
	GetOrCreate(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error)
	GetOrCreateForUpdate(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error)
	UpdateBalances(ctx context.Context, walletID uuid.UUID, expectedVersion int64, availDelta, pendDelta, withDelta decimal.Decimal) (*entity.WalletAccount, error)
	CreateLedger(ctx context.Context, ledger *entity.WalletLedger) error
	ListLedgers(ctx context.Context, walletAccountID uuid.UUID) ([]entity.WalletLedger, error)
}

type walletRepository struct {
	db database.DBTX
}

func NewWalletRepository(db database.DBTX) WalletRepository {
	return &walletRepository{db: db}
}

func (r *walletRepository) FindByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, tenant_user_id, currency, available_balance, pending_balance,
		       total_withdrawn, row_version, status, created_at, updated_at
		FROM wallet_accounts
		WHERE tenant_id = $1 AND tenant_user_id = $2 AND currency = $3
		LIMIT 1
	`
	var wallet entity.WalletAccount
	err := executor.QueryRow(ctx, query, tenantID, tenantUserID, currency).Scan(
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
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrWalletNotFound
		}
		return nil, err
	}
	return &wallet, nil
}

func (r *walletRepository) GetOrCreate(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	id := uuid.New()
	now := time.Now().UTC()

	const query = `
		INSERT INTO wallet_accounts (
			id, tenant_id, tenant_user_id, currency, available_balance, pending_balance,
			total_withdrawn, row_version, status, created_at, updated_at
		) VALUES ($1, $2, $3, $4, 0, 0, 0, 1, 'ACTIVE', $5, $5)
		ON CONFLICT (tenant_id, tenant_user_id, currency) DO NOTHING
	`
	if _, err := executor.Exec(ctx, query, id, tenantID, tenantUserID, currency, now); err != nil {
		return nil, err
	}

	return r.FindByTenantUser(ctx, tenantID, tenantUserID, currency)
}

func (r *walletRepository) GetOrCreateForUpdate(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	id := uuid.New()
	now := time.Now().UTC()

	const insertQuery = `
		INSERT INTO wallet_accounts (
			id, tenant_id, tenant_user_id, currency, available_balance, pending_balance,
			total_withdrawn, row_version, status, created_at, updated_at
		) VALUES ($1, $2, $3, $4, 0, 0, 0, 1, 'ACTIVE', $5, $5)
		ON CONFLICT (tenant_id, tenant_user_id, currency) DO NOTHING
	`
	if _, err := executor.Exec(ctx, insertQuery, id, tenantID, tenantUserID, currency, now); err != nil {
		return nil, err
	}

	const selectQuery = `
		SELECT id, tenant_id, tenant_user_id, currency, available_balance, pending_balance,
		       total_withdrawn, row_version, status, created_at, updated_at
		FROM wallet_accounts
		WHERE tenant_id = $1 AND tenant_user_id = $2 AND currency = $3
		FOR UPDATE
		LIMIT 1
	`
	var wallet entity.WalletAccount
	err := executor.QueryRow(ctx, selectQuery, tenantID, tenantUserID, currency).Scan(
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
	)
	if err != nil {
		return nil, err
	}
	return &wallet, nil
}

func (r *walletRepository) UpdateBalances(
	ctx context.Context,
	walletID uuid.UUID,
	expectedVersion int64,
	availDelta, pendDelta, withDelta decimal.Decimal,
) (*entity.WalletAccount, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	now := time.Now().UTC()

	if expectedVersion <= 0 {
		const atomicQuery = `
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
		var updated entity.WalletAccount
		err := executor.QueryRow(ctx, atomicQuery, availDelta, pendDelta, withDelta, now, walletID).Scan(
			&updated.ID,
			&updated.TenantID,
			&updated.TenantUserID,
			&updated.Currency,
			&updated.AvailableBalance,
			&updated.PendingBalance,
			&updated.TotalWithdrawn,
			&updated.RowVersion,
			&updated.Status,
			&updated.CreatedAt,
			&updated.UpdatedAt,
		)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, ErrWalletNotFound
			}
			return nil, err
		}
		if updated.PendingBalance.IsNegative() {
			return nil, errors.New("pending balance cannot be negative")
		}
		if updated.TotalWithdrawn.IsNegative() {
			return nil, errors.New("total withdrawn cannot be negative")
		}
		return &updated, nil
	}

	const selectQuery = `
		SELECT id, tenant_id, tenant_user_id, currency, available_balance, pending_balance,
		       total_withdrawn, row_version, status, created_at, updated_at
		FROM wallet_accounts
		WHERE id = $1
		LIMIT 1
	`
	var current entity.WalletAccount
	err := executor.QueryRow(ctx, selectQuery, walletID).Scan(
		&current.ID,
		&current.TenantID,
		&current.TenantUserID,
		&current.Currency,
		&current.AvailableBalance,
		&current.PendingBalance,
		&current.TotalWithdrawn,
		&current.RowVersion,
		&current.Status,
		&current.CreatedAt,
		&current.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrWalletNotFound
		}
		return nil, err
	}

	if current.RowVersion != expectedVersion {
		return nil, ErrOptimisticLockFailed
	}

	newAvail := current.AvailableBalance.Add(availDelta)
	newPend := current.PendingBalance.Add(pendDelta)
	newWith := current.TotalWithdrawn.Add(withDelta)

	if newPend.IsNegative() {
		return nil, errors.New("pending balance cannot be negative")
	}
	if newWith.IsNegative() {
		return nil, errors.New("total withdrawn cannot be negative")
	}

	const updateQuery = `
		UPDATE wallet_accounts
		SET available_balance = $1, pending_balance = $2, total_withdrawn = $3,
		    row_version = $4, updated_at = $5
		WHERE id = $6 AND row_version = $7
	`
	cmd, err := executor.Exec(ctx, updateQuery, newAvail, newPend, newWith, expectedVersion+1, now, walletID, expectedVersion)
	if err != nil {
		return nil, err
	}
	if cmd.RowsAffected() == 0 {
		return nil, ErrOptimisticLockFailed
	}

	current.AvailableBalance = newAvail
	current.PendingBalance = newPend
	current.TotalWithdrawn = newWith
	current.RowVersion = expectedVersion + 1
	current.UpdatedAt = now
	return &current, nil
}

func (r *walletRepository) CreateLedger(ctx context.Context, ledger *entity.WalletLedger) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if ledger.ID == uuid.Nil {
		ledger.ID = uuid.New()
	}
	if ledger.CreatedAt.IsZero() {
		ledger.CreatedAt = time.Now().UTC()
	}

	const query = `
		INSERT INTO wallet_ledgers (
			id, tenant_id, wallet_account_id, type, amount, available_before, available_after,
			pending_before, pending_after, reference_type, reference_id, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING created_at
	`
	return executor.QueryRow(ctx, query,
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

func (r *walletRepository) ListLedgers(ctx context.Context, walletAccountID uuid.UUID) ([]entity.WalletLedger, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, wallet_account_id, type, amount, available_before, available_after,
		       pending_before, pending_after, reference_type, reference_id, created_at
		FROM wallet_ledgers
		WHERE wallet_account_id = $1
		ORDER BY created_at ASC
	`
	rows, err := executor.Query(ctx, query, walletAccountID)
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
