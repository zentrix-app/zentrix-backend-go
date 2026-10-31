package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/domain"
)

// PayoutRepository handles persistence of broadcast and confirmed payout transactions.
type PayoutRepository interface {
	InitSchema(ctx context.Context) error
	Create(ctx context.Context, item *domain.TrackedPayout) error
	UpdateStatus(ctx context.Context, withdrawalID uuid.UUID, status string, confirmedBlock *int64, failureReason *string, updatedAt time.Time) error
	GetPendingBroadcast(ctx context.Context) ([]*domain.TrackedPayout, error)
	FindByID(ctx context.Context, withdrawalID uuid.UUID) (*domain.TrackedPayout, error)
}

type payoutRepository struct {
	db database.DBTX
}

// NewPayoutRepository creates a new PayoutRepository.
func NewPayoutRepository(db database.DBTX) PayoutRepository {
	return &payoutRepository{db: db}
}

func (r *payoutRepository) InitSchema(ctx context.Context) error {
	const query = `
		CREATE TABLE IF NOT EXISTS payout_transactions (
			withdrawal_id UUID PRIMARY KEY,
			tenant_id UUID NOT NULL,
			tenant_user_id UUID NOT NULL,
			recipient_email VARCHAR(255),
			to_address VARCHAR(42) NOT NULL,
			receive_amount NUMERIC(28,6) NOT NULL,
			tx_hash VARCHAR(66) NOT NULL,
			status VARCHAR(24) NOT NULL DEFAULT 'BROADCAST',
			broadcast_at TIMESTAMPTZ NOT NULL,
			confirmed_block BIGINT,
			failure_reason VARCHAR(500),
			updated_at TIMESTAMPTZ NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_payout_transactions_tenant ON payout_transactions(tenant_id);
		CREATE INDEX IF NOT EXISTS idx_payout_transactions_status ON payout_transactions(status);
		CREATE INDEX IF NOT EXISTS idx_payout_transactions_tx_hash ON payout_transactions(tx_hash);
	`
	_, err := r.db.Exec(ctx, query)
	return err
}

func (r *payoutRepository) Create(ctx context.Context, item *domain.TrackedPayout) error {
	const query = `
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
	_, err := r.db.Exec(ctx, query,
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
	const query = `
		UPDATE payout_transactions SET
			status = $2,
			confirmed_block = COALESCE($3, confirmed_block),
			failure_reason = COALESCE($4, failure_reason),
			updated_at = $5
		WHERE withdrawal_id = $1
	`
	_, err := r.db.Exec(ctx, query, withdrawalID, status, confirmedBlock, failureReason, updatedAt)
	return err
}

func (r *payoutRepository) GetPendingBroadcast(ctx context.Context) ([]*domain.TrackedPayout, error) {
	const query = `
		SELECT withdrawal_id, tenant_id, tenant_user_id, recipient_email, to_address,
		       receive_amount, tx_hash, status, broadcast_at, confirmed_block, failure_reason, updated_at
		FROM payout_transactions
		WHERE status = 'BROADCAST'
		ORDER BY broadcast_at ASC
	`
	rows, err := r.db.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []*domain.TrackedPayout
	for rows.Next() {
		var item domain.TrackedPayout
		if err := rows.Scan(
			&item.WithdrawalID,
			&item.TenantID,
			&item.TenantUserID,
			&item.RecipientEmail,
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
		result = append(result, &item)
	}
	return result, rows.Err()
}

func (r *payoutRepository) FindByID(ctx context.Context, withdrawalID uuid.UUID) (*domain.TrackedPayout, error) {
	const query = `
		SELECT withdrawal_id, tenant_id, tenant_user_id, recipient_email, to_address,
		       receive_amount, tx_hash, status, broadcast_at, confirmed_block, failure_reason, updated_at
		FROM payout_transactions
		WHERE withdrawal_id = $1
		LIMIT 1
	`
	var item domain.TrackedPayout
	err := r.db.QueryRow(ctx, query, withdrawalID).Scan(
		&item.WithdrawalID,
		&item.TenantID,
		&item.TenantUserID,
		&item.RecipientEmail,
		&item.ToAddress,
		&item.ReceiveAmount,
		&item.TxHash,
		&item.Status,
		&item.BroadcastAt,
		&item.ConfirmedBlock,
		&item.FailureReason,
		&item.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}
