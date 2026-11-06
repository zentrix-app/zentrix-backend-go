package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
)

// Package-level SQL query constants for payout transactions.
const (
	sqlInsertPayout = `
		INSERT INTO payout_transactions (
			withdrawal_id, tenant_id, tenant_user_id, recipient_email, to_address,
			receive_amount, tx_hash, status, broadcast_at, confirmed_block,
			failure_reason, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (withdrawal_id) DO UPDATE SET
			tx_hash = EXCLUDED.tx_hash,
			status = EXCLUDED.status,
			broadcast_at = EXCLUDED.broadcast_at,
			updated_at = EXCLUDED.updated_at
	`

	sqlUpdatePayoutStatus = `
		UPDATE payout_transactions SET
			status = $2,
			confirmed_block = COALESCE($3, confirmed_block),
			failure_reason = COALESCE($4, failure_reason),
			updated_at = $5
		WHERE withdrawal_id = $1
	`

	sqlSelectPendingBroadcast = `
		SELECT withdrawal_id, tenant_id, tenant_user_id, recipient_email, to_address,
		       receive_amount, tx_hash, status, broadcast_at, confirmed_block, failure_reason, updated_at
		FROM payout_transactions
		WHERE status = 'BROADCAST'
		ORDER BY broadcast_at ASC
	`

	sqlSelectPayoutByID = `
		SELECT withdrawal_id, tenant_id, tenant_user_id, recipient_email, to_address,
		       receive_amount, tx_hash, status, broadcast_at, confirmed_block, failure_reason, updated_at
		FROM payout_transactions
		WHERE withdrawal_id = $1
		LIMIT 1
	`
)

// PayoutRepository handles persistence of broadcast and confirmed payout transactions.
type PayoutRepository interface {
	Create(ctx context.Context, item *entity.TrackedPayout) error
	UpdateStatus(ctx context.Context, withdrawalID uuid.UUID, status string, confirmedBlock *int64, failureReason *string, updatedAt time.Time) error
	GetPendingBroadcast(ctx context.Context) ([]*entity.TrackedPayout, error)
	FindByID(ctx context.Context, withdrawalID uuid.UUID) (*entity.TrackedPayout, error)
}

type payoutRepository struct {
	db database.DBTX
}

// NewPayoutRepository creates a new PayoutRepository.
func NewPayoutRepository(db database.DBTX) PayoutRepository {
	return &payoutRepository{db: db}
}

// scanPayoutTransaction scans 12 columns from a RowScanner into a TrackedPayout entity.
func scanPayoutTransaction(s RowScanner) (*entity.TrackedPayout, error) {
	var item entity.TrackedPayout
	var recipientEmail *string

	if err := s.Scan(
		&item.WithdrawalID,
		&item.TenantID,
		&item.TenantUserID,
		&recipientEmail,
		&item.ToAddress,
		&item.ReceiveAmount,
		&item.TxHash,
		&item.Status,
		&item.BroadcastAt,
		&item.ConfirmedBlock,
		&item.FailureReason,
		&item.UpdatedAt,
	); err != nil {
		return nil, err
	}

	if recipientEmail != nil {
		item.RecipientEmail = *recipientEmail
	}

	return &item, nil
}

func (r *payoutRepository) Create(ctx context.Context, item *entity.TrackedPayout) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	_, err := executor.Exec(ctx, sqlInsertPayout,
		item.WithdrawalID,
		item.TenantID,
		item.TenantUserID,
		item.RecipientEmail,
		item.ToAddress,
		item.ReceiveAmount,
		item.TxHash,
		item.Status,
		item.BroadcastAt,
		item.ConfirmedBlock,
		item.FailureReason,
		item.UpdatedAt,
	)
	return err
}

func (r *payoutRepository) UpdateStatus(
	ctx context.Context,
	withdrawalID uuid.UUID,
	status string,
	confirmedBlock *int64,
	failureReason *string,
	updatedAt time.Time,
) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	_, err := executor.Exec(ctx, sqlUpdatePayoutStatus, withdrawalID, status, confirmedBlock, failureReason, updatedAt)
	return err
}

func (r *payoutRepository) GetPendingBroadcast(ctx context.Context) ([]*entity.TrackedPayout, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	rows, err := executor.Query(ctx, sqlSelectPendingBroadcast)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []*entity.TrackedPayout
	for rows.Next() {
		item, err := scanPayoutTransaction(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func (r *payoutRepository) FindByID(ctx context.Context, withdrawalID uuid.UUID) (*entity.TrackedPayout, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	row := executor.QueryRow(ctx, sqlSelectPayoutByID, withdrawalID)
	item, err := scanPayoutTransaction(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrPayoutNotFound
		}
		return nil, err
	}
	return item, nil
}
