package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

const (
	queryTransactionFindByID = `
		SELECT id, tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type,
		       original_transaction_id, symbol, lots, open_time, close_time, rebate_amount,
		       rebate_currency, rebate_usd, status, received_at, created_at, updated_at
		FROM transactions
		WHERE id = $1
		LIMIT 1
	`

	queryTransactionFindByExternalID = `
		SELECT id, tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type,
		       original_transaction_id, symbol, lots, open_time, close_time, rebate_amount,
		       rebate_currency, rebate_usd, status, received_at, created_at, updated_at
		FROM transactions
		WHERE tenant_id = $1 AND external_transaction_id = $2
		LIMIT 1
	`

	queryTransactionCreate = `
		INSERT INTO transactions (
			id, tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type,
			original_transaction_id, symbol, lots, open_time, close_time, rebate_amount,
			rebate_currency, rebate_usd, status, received_at, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)
		RETURNING received_at, created_at, updated_at
	`

	queryTransactionSumClawbackUsd = `
		SELECT COALESCE(SUM(-rebate_usd), 0)
		FROM transactions
		WHERE original_transaction_id = $1 AND type = $2
	`

	queryTransactionUpdateStatus = `
		UPDATE transactions
		SET status = $1, updated_at = $2
		WHERE id = $3
	`

	queryTransactionFindClawbackByOriginalID = `
		SELECT id, tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type,
		       original_transaction_id, symbol, lots, open_time, close_time, rebate_amount,
		       rebate_currency, rebate_usd, status, received_at, created_at, updated_at
		FROM transactions
		WHERE tenant_id = $1 AND original_transaction_id = $2 AND type = 'CLAWBACK'
		LIMIT 1
	`

	queryTransactionListByTenant = `
		SELECT id, tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type,
		       original_transaction_id, symbol, lots, open_time, close_time, rebate_amount,
		       rebate_currency, rebate_usd, status, received_at, created_at, updated_at
		FROM transactions
		WHERE tenant_id = $1
		ORDER BY close_time DESC
		LIMIT $2 OFFSET $3
	`

	queryTransactionListByTenantUser = `
		SELECT id, tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type,
		       original_transaction_id, symbol, lots, open_time, close_time, rebate_amount,
		       rebate_currency, rebate_usd, status, received_at, created_at, updated_at
		FROM transactions
		WHERE tenant_id = $1 AND (tenant_user_id = $2 OR trading_account_id IN (
			SELECT id FROM trading_accounts WHERE tenant_user_id = $2
		))
		ORDER BY close_time DESC
		LIMIT $3 OFFSET $4
	`

	queryTransactionListByDownlines = `
		SELECT id, tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type,
		       original_transaction_id, symbol, lots, open_time, close_time, rebate_amount,
		       rebate_currency, rebate_usd, status, received_at, created_at, updated_at
		FROM transactions
		WHERE tenant_id = $1 AND tenant_user_id = ANY($2)
		ORDER BY close_time DESC
		LIMIT $3 OFFSET $4
	`

	queryTransactionPeriodVolumeSumByUsers = `
		SELECT COALESCE(SUM(lots), 0)
		FROM transactions
		WHERE tenant_id = $1 AND type = 'TRADE' AND close_time >= $3 AND close_time < $4
		  AND (tenant_user_id = ANY($2) OR trading_account_id IN (
			SELECT id FROM trading_accounts WHERE tenant_user_id = ANY($2)
		  ))
	`

	queryGetTradingAccountNumber = `
		SELECT COALESCE((SELECT account_number FROM trading_accounts WHERE id = $1 LIMIT 1), '')
	`
)

type TransactionRepository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*entity.Transaction, error)
	FindByExternalID(ctx context.Context, tenantID uuid.UUID, externalID string) (*entity.Transaction, error)
	FindClawbackByOriginalID(ctx context.Context, tenantID uuid.UUID, originalID uuid.UUID) (*entity.Transaction, error)
	ListByTenant(ctx context.Context, tenantID uuid.UUID, limit, offset int) ([]*entity.Transaction, error)
	ListByDownlines(ctx context.Context, tenantID uuid.UUID, downlineUserIDs []uuid.UUID, limit, offset int) ([]*entity.Transaction, error)
	ListByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID, limit, offset int) ([]*entity.Transaction, error)
	GetTradingAccountNumber(ctx context.Context, tradingAccountID uuid.UUID) (string, error)
	Create(ctx context.Context, tx *entity.Transaction) error
	// SumClawbackUsd returns the USD already recalled from an original trade (positive).
	SumClawbackUsd(ctx context.Context, originalTxID uuid.UUID) (decimal.Decimal, error)
	UpdateStatus(ctx context.Context, id uuid.UUID, status string) error
	GetPeriodVolumeSum(ctx context.Context, tenantID uuid.UUID, from, to time.Time) (decimal.Decimal, error)
	// GetPeriodVolumeSumByUsers sums trade lots of the given tenant users (same ownership rule as ListByTenantUser).
	GetPeriodVolumeSumByUsers(ctx context.Context, tenantID uuid.UUID, tenantUserIDs []uuid.UUID, from, to time.Time) (decimal.Decimal, error)
}

type transactionRepository struct {
	db database.DBTX
}

func NewTransactionRepository(db database.DBTX) TransactionRepository {
	return &transactionRepository{db: db}
}

func scanTransactionRow(row pgx.Row) (*entity.Transaction, error) {
	var tx entity.Transaction
	err := row.Scan(
		&tx.ID,
		&tx.TenantID,
		&tx.TenantUserID,
		&tx.TradingAccountID,
		&tx.ExternalTransactionID,
		&tx.Type,
		&tx.OriginalTransactionID,
		&tx.Symbol,
		&tx.Lots,
		&tx.OpenTime,
		&tx.CloseTime,
		&tx.RebateAmount,
		&tx.RebateCurrency,
		&tx.RebateUsd,
		&tx.Status,
		&tx.ReceivedAt,
		&tx.CreatedAt,
		&tx.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTransactionNotFound
		}
		return nil, err
	}
	return &tx, nil
}

func scanTransactionRows(rows pgx.Rows) ([]*entity.Transaction, error) {
	defer rows.Close()
	var list []*entity.Transaction
	for rows.Next() {
		var tx entity.Transaction
		err := rows.Scan(
			&tx.ID,
			&tx.TenantID,
			&tx.TenantUserID,
			&tx.TradingAccountID,
			&tx.ExternalTransactionID,
			&tx.Type,
			&tx.OriginalTransactionID,
			&tx.Symbol,
			&tx.Lots,
			&tx.OpenTime,
			&tx.CloseTime,
			&tx.RebateAmount,
			&tx.RebateCurrency,
			&tx.RebateUsd,
			&tx.Status,
			&tx.ReceivedAt,
			&tx.CreatedAt,
			&tx.UpdatedAt,
		)
		if err != nil {
			return nil, err
		}
		list = append(list, &tx)
	}
	return list, rows.Err()
}

func (r *transactionRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.Transaction, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	return scanTransactionRow(executor.QueryRow(ctx, queryTransactionFindByID, id))
}

func (r *transactionRepository) FindByExternalID(ctx context.Context, tenantID uuid.UUID, externalID string) (*entity.Transaction, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	return scanTransactionRow(executor.QueryRow(ctx, queryTransactionFindByExternalID, tenantID, externalID))
}

func (r *transactionRepository) FindClawbackByOriginalID(ctx context.Context, tenantID uuid.UUID, originalID uuid.UUID) (*entity.Transaction, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	return scanTransactionRow(executor.QueryRow(ctx, queryTransactionFindClawbackByOriginalID, tenantID, originalID))
}

func (r *transactionRepository) ListByTenant(ctx context.Context, tenantID uuid.UUID, limit, offset int) ([]*entity.Transaction, error) {
	limit, offset = response.NormalizeLimitOffset(limit, offset, 20, 100)
	executor := database.ResolveExecutor(ctx, r.db, nil)
	rows, err := executor.Query(ctx, queryTransactionListByTenant, tenantID, limit, offset)
	if err != nil {
		return nil, err
	}
	return scanTransactionRows(rows)
}

func (r *transactionRepository) ListByDownlines(ctx context.Context, tenantID uuid.UUID, downlineUserIDs []uuid.UUID, limit, offset int) ([]*entity.Transaction, error) {
	limit, offset = response.NormalizeLimitOffset(limit, offset, 20, 100)
	executor := database.ResolveExecutor(ctx, r.db, nil)
	rows, err := executor.Query(ctx, queryTransactionListByDownlines, tenantID, downlineUserIDs, limit, offset)
	if err != nil {
		return nil, err
	}
	return scanTransactionRows(rows)
}

func (r *transactionRepository) ListByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID, limit, offset int) ([]*entity.Transaction, error) {
	limit, offset = response.NormalizeLimitOffset(limit, offset, 20, 100)
	executor := database.ResolveExecutor(ctx, r.db, nil)
	rows, err := executor.Query(ctx, queryTransactionListByTenantUser, tenantID, tenantUserID, limit, offset)
	if err != nil {
		return nil, err
	}
	return scanTransactionRows(rows)
}

func (r *transactionRepository) GetTradingAccountNumber(ctx context.Context, tradingAccountID uuid.UUID) (string, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var accountNum string
	err := executor.QueryRow(ctx, queryGetTradingAccountNumber, tradingAccountID).Scan(&accountNum)
	return accountNum, err
}

func (r *transactionRepository) Create(ctx context.Context, tx *entity.Transaction) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if tx.ID == uuid.Nil {
		tx.ID = uuid.New()
	}
	now := time.Now().UTC()
	if tx.ReceivedAt.IsZero() {
		tx.ReceivedAt = now
	}
	if tx.CreatedAt.IsZero() {
		tx.CreatedAt = now
	}
	tx.UpdatedAt = now

	return executor.QueryRow(ctx, queryTransactionCreate,
		tx.ID,
		tx.TenantID,
		tx.TenantUserID,
		tx.TradingAccountID,
		tx.ExternalTransactionID,
		tx.Type,
		tx.OriginalTransactionID,
		tx.Symbol,
		tx.Lots,
		tx.OpenTime,
		tx.CloseTime,
		tx.RebateAmount,
		tx.RebateCurrency,
		tx.RebateUsd,
		tx.Status,
		tx.ReceivedAt,
		tx.CreatedAt,
		tx.UpdatedAt,
	).Scan(&tx.ReceivedAt, &tx.CreatedAt, &tx.UpdatedAt)
}

func (r *transactionRepository) SumClawbackUsd(ctx context.Context, originalTxID uuid.UUID) (decimal.Decimal, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var total decimal.Decimal
	err := executor.QueryRow(ctx, queryTransactionSumClawbackUsd, originalTxID, entity.TransactionTypeClawback).Scan(&total)
	if err != nil {
		return decimal.Zero, err
	}
	return total, nil
}

func (r *transactionRepository) UpdateStatus(ctx context.Context, id uuid.UUID, status string) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	_, err := executor.Exec(ctx, queryTransactionUpdateStatus, status, time.Now().UTC(), id)
	return err
}

func (r *transactionRepository) GetPeriodVolumeSum(ctx context.Context, tenantID uuid.UUID, from, to time.Time) (decimal.Decimal, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	query := `
		SELECT COALESCE(SUM(lots), 0)
		FROM transactions
		WHERE tenant_id = $1 AND type = 'TRADE' AND close_time >= $2 AND close_time < $3;
	`
	var sum decimal.Decimal
	err := executor.QueryRow(ctx, query, tenantID, from, to).Scan(&sum)
	return sum, err
}

func (r *transactionRepository) GetPeriodVolumeSumByUsers(ctx context.Context, tenantID uuid.UUID, tenantUserIDs []uuid.UUID, from, to time.Time) (decimal.Decimal, error) {
	if len(tenantUserIDs) == 0 {
		return decimal.Zero, nil
	}
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var sum decimal.Decimal
	err := executor.QueryRow(ctx, queryTransactionPeriodVolumeSumByUsers, tenantID, tenantUserIDs, from, to).Scan(&sum)
	return sum, err
}
