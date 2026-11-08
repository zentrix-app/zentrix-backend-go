package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
)

var (
	ErrPayoutNotFound = errors.New("payout transaction not found")
	// ErrStateConflict means the payout is no longer in the state the transition expected.
	ErrStateConflict = errors.New("payout transaction state changed concurrently")
)

const payoutColumns = `withdrawal_id, tenant_id, tenant_user_id, recipient_email, to_address,
	amount, fee, receive_amount, tx_hash, status, broadcast_at, confirmed_block, failure_reason, updated_at`

const (
	sqlClaimPayout = `
		INSERT INTO payout_transactions (
			withdrawal_id, tenant_id, tenant_user_id, recipient_email, to_address,
			amount, fee, receive_amount, tx_hash, status, broadcast_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, '', 'SIGNING', $9, $9)
		ON CONFLICT (withdrawal_id) DO NOTHING
	`
	sqlSelectPayoutForUpdate = `SELECT ` + payoutColumns + ` FROM payout_transactions WHERE withdrawal_id = $1 FOR UPDATE`
	sqlSelectPayoutByID      = `SELECT ` + payoutColumns + ` FROM payout_transactions WHERE withdrawal_id = $1`
	sqlSetTxHash             = `
		UPDATE payout_transactions SET tx_hash = $2, updated_at = $3
		WHERE withdrawal_id = $1 AND status = 'SIGNING' AND tx_hash = ''
	`
	sqlTransition = `
		UPDATE payout_transactions SET
			status = $3,
			broadcast_at = COALESCE($4, broadcast_at),
			confirmed_block = $5,
			failure_reason = $6,
			updated_at = $7
		WHERE withdrawal_id = $1 AND status = ANY($2)
	`
	// Oldest first; rows checked in this cycle move to the back via Touch.
	// A SIGNING row with a hash older than $2 lost its post-broadcast write and is tracked like BROADCAST.
	sqlNextBroadcast = `
		SELECT ` + payoutColumns + ` FROM payout_transactions
		WHERE updated_at < $1
		  AND (status = 'BROADCAST' OR (status = 'SIGNING' AND tx_hash <> '' AND updated_at < $2))
		ORDER BY updated_at
		LIMIT 1
		FOR UPDATE SKIP LOCKED
	`
	sqlTouch       = `UPDATE payout_transactions SET updated_at = $2 WHERE withdrawal_id = $1`
	sqlCountActive = `SELECT count(*) FROM payout_transactions WHERE status IN ('SIGNING', 'BROADCAST')`
)

// Transition moves a payout to Status if it is still in one of From.
type Transition struct {
	From           []string
	Status         string
	BroadcastAt    *time.Time
	ConfirmedBlock *int64
	FailureReason  *string
	At             time.Time
}

// PayoutRepository persists payouts. Claim, NextBroadcast and the writes that follow them
// must run inside one transaction (see WithinTransaction).
type PayoutRepository interface {
	WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error
	// Claim inserts a SIGNING row unless one exists, then returns the row locked.
	Claim(ctx context.Context, p *entity.TrackedPayout) (*entity.TrackedPayout, error)
	// Lock returns the payout locked for the rest of the transaction.
	Lock(ctx context.Context, withdrawalID uuid.UUID) (*entity.TrackedPayout, error)
	SetTxHash(ctx context.Context, withdrawalID uuid.UUID, txHash string, at time.Time) error
	Transition(ctx context.Context, withdrawalID uuid.UUID, t Transition) error
	// NextBroadcast locks the oldest payout to check (BROADCAST, or SIGNING with a hash idle since staleBefore); nil when none.
	NextBroadcast(ctx context.Context, before, staleBefore time.Time) (*entity.TrackedPayout, error)
	Touch(ctx context.Context, withdrawalID uuid.UUID, at time.Time) error
	FindByID(ctx context.Context, withdrawalID uuid.UUID) (*entity.TrackedPayout, error)
	CountActive(ctx context.Context) (int, error)
}

type payoutRepository struct {
	pool *pgxpool.Pool
}

func NewPayoutRepository(pool *pgxpool.Pool) PayoutRepository {
	return &payoutRepository{pool: pool}
}

func (r *payoutRepository) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return database.WithinTransaction(ctx, r.pool, fn)
}

func (r *payoutRepository) exec(ctx context.Context) database.DBTX {
	return database.ResolveExecutor(ctx, r.pool, nil)
}

func scanPayout(row pgx.Row) (*entity.TrackedPayout, error) {
	var p entity.TrackedPayout
	var email *string
	err := row.Scan(&p.WithdrawalID, &p.TenantID, &p.TenantUserID, &email, &p.ToAddress,
		&p.Amount, &p.Fee, &p.ReceiveAmount, &p.TxHash, &p.Status, &p.BroadcastAt,
		&p.ConfirmedBlock, &p.FailureReason, &p.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if email != nil {
		p.RecipientEmail = *email
	}
	return &p, nil
}

func (r *payoutRepository) Claim(ctx context.Context, p *entity.TrackedPayout) (*entity.TrackedPayout, error) {
	if _, err := r.exec(ctx).Exec(ctx, sqlClaimPayout, p.WithdrawalID, p.TenantID, p.TenantUserID,
		p.RecipientEmail, p.ToAddress, p.Amount, p.Fee, p.ReceiveAmount, p.UpdatedAt); err != nil {
		return nil, err
	}
	return scanPayout(r.exec(ctx).QueryRow(ctx, sqlSelectPayoutForUpdate, p.WithdrawalID))
}

func (r *payoutRepository) Lock(ctx context.Context, withdrawalID uuid.UUID) (*entity.TrackedPayout, error) {
	p, err := scanPayout(r.exec(ctx).QueryRow(ctx, sqlSelectPayoutForUpdate, withdrawalID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrPayoutNotFound
	}
	return p, err
}

func (r *payoutRepository) SetTxHash(ctx context.Context, withdrawalID uuid.UUID, txHash string, at time.Time) error {
	return r.mustAffect(r.exec(ctx).Exec(ctx, sqlSetTxHash, withdrawalID, txHash, at))
}

func (r *payoutRepository) Transition(ctx context.Context, withdrawalID uuid.UUID, t Transition) error {
	return r.mustAffect(r.exec(ctx).Exec(ctx, sqlTransition, withdrawalID, t.From, t.Status,
		t.BroadcastAt, t.ConfirmedBlock, t.FailureReason, t.At))
}

func (r *payoutRepository) NextBroadcast(ctx context.Context, before, staleBefore time.Time) (*entity.TrackedPayout, error) {
	p, err := scanPayout(r.exec(ctx).QueryRow(ctx, sqlNextBroadcast, before, staleBefore))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return p, err
}

func (r *payoutRepository) Touch(ctx context.Context, withdrawalID uuid.UUID, at time.Time) error {
	_, err := r.exec(ctx).Exec(ctx, sqlTouch, withdrawalID, at)
	return err
}

func (r *payoutRepository) FindByID(ctx context.Context, withdrawalID uuid.UUID) (*entity.TrackedPayout, error) {
	p, err := scanPayout(r.exec(ctx).QueryRow(ctx, sqlSelectPayoutByID, withdrawalID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrPayoutNotFound
	}
	return p, err
}

func (r *payoutRepository) CountActive(ctx context.Context) (int, error) {
	var n int
	err := r.exec(ctx).QueryRow(ctx, sqlCountActive).Scan(&n)
	return n, err
}

func (r *payoutRepository) mustAffect(tag pgconn.CommandTag, err error) error {
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrStateConflict
	}
	return nil
}
