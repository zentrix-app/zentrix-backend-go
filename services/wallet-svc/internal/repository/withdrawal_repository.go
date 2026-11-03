package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

type WithdrawalRepository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*entity.Withdrawal, error)
	FindByIdempotencyKey(ctx context.Context, tenantID uuid.UUID, key string) (*entity.Withdrawal, error)
	Create(ctx context.Context, w *entity.Withdrawal) error
	UpdateStatus(ctx context.Context, id uuid.UUID, status string, txHash *string, failureReason *string) error
}

type withdrawalRepository struct {
	db database.DBTX
}

func NewWithdrawalRepository(db database.DBTX) WithdrawalRepository {
	return &withdrawalRepository{db: db}
}

func (r *withdrawalRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.Withdrawal, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, tenant_user_id, wallet_account_id, user_wallet_id, amount, fee,
		       receive_amount, network, wallet_address, status, tx_hash, idempotency_key,
		       requested_at, broadcast_at, confirmed_block, completed_at, failure_reason,
		       reviewed_by, created_at, updated_at
		FROM withdrawals
		WHERE id = $1
		LIMIT 1
	`
	var w entity.Withdrawal
	err := executor.QueryRow(ctx, query, id).Scan(
		&w.ID,
		&w.TenantID,
		&w.TenantUserID,
		&w.WalletAccountID,
		&w.UserWalletID,
		&w.Amount,
		&w.Fee,
		&w.ReceiveAmount,
		&w.Network,
		&w.WalletAddress,
		&w.Status,
		&w.TxHash,
		&w.IdempotencyKey,
		&w.RequestedAt,
		&w.BroadcastAt,
		&w.ConfirmedBlock,
		&w.CompletedAt,
		&w.FailureReason,
		&w.ReviewedBy,
		&w.CreatedAt,
		&w.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func (r *withdrawalRepository) FindByIdempotencyKey(ctx context.Context, tenantID uuid.UUID, key string) (*entity.Withdrawal, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, tenant_user_id, wallet_account_id, user_wallet_id, amount, fee,
		       receive_amount, network, wallet_address, status, tx_hash, idempotency_key,
		       requested_at, broadcast_at, confirmed_block, completed_at, failure_reason,
		       reviewed_by, created_at, updated_at
		FROM withdrawals
		WHERE tenant_id = $1 AND idempotency_key = $2
		LIMIT 1
	`
	var w entity.Withdrawal
	err := executor.QueryRow(ctx, query, tenantID, key).Scan(
		&w.ID,
		&w.TenantID,
		&w.TenantUserID,
		&w.WalletAccountID,
		&w.UserWalletID,
		&w.Amount,
		&w.Fee,
		&w.ReceiveAmount,
		&w.Network,
		&w.WalletAddress,
		&w.Status,
		&w.TxHash,
		&w.IdempotencyKey,
		&w.RequestedAt,
		&w.BroadcastAt,
		&w.ConfirmedBlock,
		&w.CompletedAt,
		&w.FailureReason,
		&w.ReviewedBy,
		&w.CreatedAt,
		&w.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &w, nil
}

func (r *withdrawalRepository) Create(ctx context.Context, w *entity.Withdrawal) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if w.ID == uuid.Nil {
		w.ID = uuid.New()
	}
	now := time.Now().UTC()
	if w.RequestedAt.IsZero() {
		w.RequestedAt = now
	}
	if w.CreatedAt.IsZero() {
		w.CreatedAt = now
	}
	w.UpdatedAt = now

	const query = `
		INSERT INTO withdrawals (
			id, tenant_id, tenant_user_id, wallet_account_id, user_wallet_id, amount, fee,
			receive_amount, network, wallet_address, status, tx_hash, idempotency_key,
			requested_at, broadcast_at, confirmed_block, completed_at, failure_reason,
			reviewed_by, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21)
		RETURNING requested_at, created_at, updated_at
	`
	return executor.QueryRow(ctx, query,
		w.ID,
		w.TenantID,
		w.TenantUserID,
		w.WalletAccountID,
		w.UserWalletID,
		w.Amount,
		w.Fee,
		w.ReceiveAmount,
		w.Network,
		w.WalletAddress,
		w.Status,
		w.TxHash,
		w.IdempotencyKey,
		w.RequestedAt,
		w.BroadcastAt,
		w.ConfirmedBlock,
		w.CompletedAt,
		w.FailureReason,
		w.ReviewedBy,
		w.CreatedAt,
		w.UpdatedAt,
	).Scan(&w.RequestedAt, &w.CreatedAt, &w.UpdatedAt)
}

func (r *withdrawalRepository) UpdateStatus(ctx context.Context, id uuid.UUID, status string, txHash *string, failureReason *string) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	now := time.Now().UTC()
	const query = `
		UPDATE withdrawals
		SET status = $1,
		    tx_hash = COALESCE($2, tx_hash),
		    failure_reason = COALESCE($3, failure_reason),
		    updated_at = $4
		WHERE id = $5
	`
	_, err := executor.Exec(ctx, query, status, txHash, failureReason, now, id)
	return err
}
