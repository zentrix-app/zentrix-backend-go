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
	withdrawalColumns = `id, tenant_id, tenant_user_id, wallet_account_id, user_wallet_id, amount, fee,
		       receive_amount, network, wallet_address, status, tx_hash, idempotency_key,
		       requested_at, broadcast_at, confirmed_block, completed_at, failure_reason,
		       reviewed_by, created_at, updated_at, approved_by, approved_at, source, requested_by_admin`

	queryWithdrawalFindByID = `
		SELECT ` + withdrawalColumns + `
		FROM withdrawals
		WHERE id = $1
		LIMIT 1
	`

	queryWithdrawalFindByIDForUpdate = `
		SELECT ` + withdrawalColumns + `
		FROM withdrawals
		WHERE id = $1
		FOR UPDATE
	`

	queryWithdrawalFindByIdempotencyKey = `
		SELECT ` + withdrawalColumns + `
		FROM withdrawals
		WHERE tenant_id = $1 AND idempotency_key = $2
		LIMIT 1
	`

	queryWithdrawalCreate = `
		INSERT INTO withdrawals (
			id, tenant_id, tenant_user_id, wallet_account_id, user_wallet_id, amount, fee,
			receive_amount, network, wallet_address, status, tx_hash, idempotency_key,
			requested_at, broadcast_at, confirmed_block, completed_at, failure_reason,
			reviewed_by, created_at, updated_at, source, requested_by_admin
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23)
		RETURNING requested_at, created_at, updated_at
	`

	queryWithdrawalTransitionStatus = `
		UPDATE withdrawals
		SET status = $1,
		    tx_hash = COALESCE($2, tx_hash),
		    failure_reason = CASE WHEN $9 THEN NULL ELSE COALESCE($3, failure_reason) END,
		    confirmed_block = COALESCE($4, confirmed_block),
		    completed_at = COALESCE($5, completed_at),
		    reviewed_by = COALESCE($10, reviewed_by),
		    approved_by = COALESCE($11, approved_by),
		    approved_at = COALESCE($12, approved_at),
		    updated_at = $6
		WHERE id = $7 AND status = ANY($8)
	`

	queryWithdrawalRecordBroadcast = `
		UPDATE withdrawals
		SET status = $1, tx_hash = COALESCE($2, tx_hash), broadcast_at = $3, updated_at = $3
		WHERE id = $4 AND status = $5
	`

	queryWithdrawalListByTenantUser = `
		SELECT ` + withdrawalColumns + `
		FROM withdrawals
		WHERE tenant_id = $1 AND tenant_user_id = $2
		ORDER BY requested_at DESC, id DESC
		LIMIT $3 OFFSET $4
	`

	queryWithdrawalCountByTenantUser = `
		SELECT COUNT(*)
		FROM withdrawals
		WHERE tenant_id = $1 AND tenant_user_id = $2
	`

	queryWithdrawalHasInFlight = `
		SELECT EXISTS (SELECT 1 FROM withdrawals WHERE tenant_id = $1 AND tenant_user_id = $2 AND status = ANY($3))
	`

	queryWithdrawalKYCApproved = `
		SELECT EXISTS (SELECT 1 FROM kyc_profiles WHERE tenant_user_id = $1 AND status = 'APPROVED')
	`

	queryWithdrawalSumUnapprovedSince = `
		SELECT COALESCE(SUM(amount), 0)
		FROM withdrawals
		WHERE tenant_id = $1 AND tenant_user_id = $2 AND requested_at >= $3 AND status <> $4 AND approved_by IS NULL
	`
)

func scanWithdrawal(s rowScanner) (*entity.Withdrawal, error) {
	var w entity.Withdrawal
	if err := s.Scan(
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
		&w.ApprovedBy,
		&w.ApprovedAt,
		&w.Source,
		&w.RequestedByAdmin,
	); err != nil {
		return nil, err
	}
	return &w, nil
}

// WithdrawalTransition is the new state written by TransitionStatus; nil fields keep their current value.
type WithdrawalTransition struct {
	Status             string
	TxHash             *string
	FailureReason      *string
	ClearFailureReason bool // e.g. a review reason must not survive a successful confirm
	ConfirmedBlock     *int64
	CompletedAt        *time.Time
	ReviewedBy         *uuid.UUID
	ApprovedBy         *uuid.UUID
	ApprovedAt         *time.Time
}

type WithdrawalRepository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*entity.Withdrawal, error)
	// FindByIDForUpdate row-locks the withdrawal; call inside a transaction.
	FindByIDForUpdate(ctx context.Context, id uuid.UUID) (*entity.Withdrawal, error)
	FindByIdempotencyKey(ctx context.Context, tenantID uuid.UUID, key string) (*entity.Withdrawal, error)
	Create(ctx context.Context, w *entity.Withdrawal) error
	// ListByTenantUserID retrieves paginated withdrawals for a user ordered by requested_at DESC.
	ListByTenantUserID(ctx context.Context, tenantID, tenantUserID uuid.UUID, limit, offset int) ([]entity.Withdrawal, error)
	// CountByTenantUserID returns total withdrawal count for pagination metadata.
	CountByTenantUserID(ctx context.Context, tenantID, tenantUserID uuid.UUID) (int64, error)
	// HasInFlight reports a withdrawal that is not CONFIRMED or FAILED yet.
	HasInFlight(ctx context.Context, tenantID, tenantUserID uuid.UUID) (bool, error)
	// KYCApproved reports whether the member's identity check was approved.
	KYCApproved(ctx context.Context, tenantUserID uuid.UUID) (bool, error)
	// SumUnapprovedSince totals withdrawals requested since then, without FAILED ones and those an admin approved.
	SumUnapprovedSince(ctx context.Context, tenantID, tenantUserID uuid.UUID, since time.Time) (decimal.Decimal, error)
	// TransitionStatus applies t only if the current status is in from, else ErrWithdrawalStateConflict.
	TransitionStatus(ctx context.Context, id uuid.UUID, from []string, t WithdrawalTransition) error
	RecordBroadcast(ctx context.Context, id uuid.UUID, txHash *string, broadcastAt time.Time) error
}

type withdrawalRepository struct {
	db database.DBTX
}

func NewWithdrawalRepository(db database.DBTX) WithdrawalRepository {
	return &withdrawalRepository{db: db}
}

func (r *withdrawalRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.Withdrawal, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	w, err := scanWithdrawal(executor.QueryRow(ctx, queryWithdrawalFindByID, id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrWithdrawalNotFound
		}
		return nil, err
	}
	return w, nil
}

func (r *withdrawalRepository) FindByIDForUpdate(ctx context.Context, id uuid.UUID) (*entity.Withdrawal, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	w, err := scanWithdrawal(executor.QueryRow(ctx, queryWithdrawalFindByIDForUpdate, id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrWithdrawalNotFound
		}
		return nil, err
	}
	return w, nil
}

func (r *withdrawalRepository) FindByIdempotencyKey(ctx context.Context, tenantID uuid.UUID, key string) (*entity.Withdrawal, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	w, err := scanWithdrawal(executor.QueryRow(ctx, queryWithdrawalFindByIdempotencyKey, tenantID, key))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return w, nil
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
	if w.Source == "" {
		w.Source = entity.WithdrawalSourceManual
	}

	return executor.QueryRow(ctx, queryWithdrawalCreate,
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
		w.Source,
		w.RequestedByAdmin,
	).Scan(&w.RequestedAt, &w.CreatedAt, &w.UpdatedAt)
}

func (r *withdrawalRepository) ListByTenantUserID(ctx context.Context, tenantID, tenantUserID uuid.UUID, limit, offset int) ([]entity.Withdrawal, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}

	rows, err := executor.Query(ctx, queryWithdrawalListByTenantUser, tenantID, tenantUserID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []entity.Withdrawal
	for rows.Next() {
		w, err := scanWithdrawal(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *w)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if list == nil {
		list = []entity.Withdrawal{}
	}
	return list, nil
}

func (r *withdrawalRepository) CountByTenantUserID(ctx context.Context, tenantID, tenantUserID uuid.UUID) (int64, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var total int64
	if err := executor.QueryRow(ctx, queryWithdrawalCountByTenantUser, tenantID, tenantUserID).Scan(&total); err != nil {
		return 0, err
	}
	return total, nil
}

func (r *withdrawalRepository) HasInFlight(ctx context.Context, tenantID, tenantUserID uuid.UUID) (bool, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var found bool
	err := executor.QueryRow(ctx, queryWithdrawalHasInFlight, tenantID, tenantUserID, entity.InFlightWithdrawalStatuses).Scan(&found)
	return found, err
}

func (r *withdrawalRepository) KYCApproved(ctx context.Context, tenantUserID uuid.UUID) (bool, error) {
	var approved bool
	err := database.ResolveExecutor(ctx, r.db, nil).QueryRow(ctx, queryWithdrawalKYCApproved, tenantUserID).Scan(&approved)
	return approved, err
}

func (r *withdrawalRepository) SumUnapprovedSince(ctx context.Context, tenantID, tenantUserID uuid.UUID, since time.Time) (decimal.Decimal, error) {
	var total decimal.Decimal
	err := database.ResolveExecutor(ctx, r.db, nil).
		QueryRow(ctx, queryWithdrawalSumUnapprovedSince, tenantID, tenantUserID, since, entity.WithdrawalStatusFailed).Scan(&total)
	return total, err
}

func (r *withdrawalRepository) TransitionStatus(ctx context.Context, id uuid.UUID, from []string, t WithdrawalTransition) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	tag, err := executor.Exec(ctx, queryWithdrawalTransitionStatus,
		t.Status, t.TxHash, t.FailureReason, t.ConfirmedBlock, t.CompletedAt, time.Now().UTC(), id, from,
		t.ClearFailureReason, t.ReviewedBy, t.ApprovedBy, t.ApprovedAt)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrWithdrawalStateConflict
	}
	return nil
}

func (r *withdrawalRepository) RecordBroadcast(ctx context.Context, id uuid.UUID, txHash *string, broadcastAt time.Time) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	tag, err := executor.Exec(ctx, queryWithdrawalRecordBroadcast,
		entity.WithdrawalStatusBroadcast, txHash, broadcastAt, id, entity.WithdrawalStatusPending)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrWithdrawalStateConflict
	}
	return nil
}
