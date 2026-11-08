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
)

type TransactionRepository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*entity.Transaction, error)
	FindByExternalID(ctx context.Context, tenantID uuid.UUID, externalID string) (*entity.Transaction, error)
	Create(ctx context.Context, tx *entity.Transaction) error
	// SumClawbackUsd returns the USD already recalled from an original trade (positive).
	SumClawbackUsd(ctx context.Context, originalTxID uuid.UUID) (decimal.Decimal, error)
	UpdateStatus(ctx context.Context, id uuid.UUID, status string) error
}

type transactionRepository struct {
	db database.DBTX
}

func NewTransactionRepository(db database.DBTX) TransactionRepository {
	return &transactionRepository{db: db}
}

func (r *transactionRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.Transaction, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var tx entity.Transaction
	err := executor.QueryRow(ctx, queryTransactionFindByID, id).Scan(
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

func (r *transactionRepository) FindByExternalID(ctx context.Context, tenantID uuid.UUID, externalID string) (*entity.Transaction, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var tx entity.Transaction
	err := executor.QueryRow(ctx, queryTransactionFindByExternalID, tenantID, externalID).Scan(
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
