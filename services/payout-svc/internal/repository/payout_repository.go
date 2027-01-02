package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
)

var (
	ErrPayoutNotFound     = errors.New("payout transaction not found")
	ErrWithdrawalNotFound = errors.New("withdrawal not found")
	// ErrStateConflict means the payout is no longer in the state the transition expected.
	ErrStateConflict = errors.New("payout transaction state changed concurrently")
)

const payoutColumns = `withdrawal_id, tenant_id, tenant_user_id, recipient_email, to_address,
	amount, fee, receive_amount, tx_hash, status, broadcast_at, confirmed_block, failure_reason, updated_at, expires_at,
	COALESCE(vault_address, ''), COALESCE(chain_id, 0), queued_since, next_attempt_at, queue_reason, COALESCE(request_id, ''), send_error`

const (
	sqlClaimPayout = `
		INSERT INTO payout_transactions (
			withdrawal_id, tenant_id, tenant_user_id, recipient_email, to_address,
			amount, fee, receive_amount, tx_hash, status, broadcast_at, updated_at, request_id
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, '', 'SIGNING', $9, $9, NULLIF($10, ''))
		ON CONFLICT (withdrawal_id) DO NOTHING
	`
	sqlSelectPayoutForUpdate = `SELECT ` + payoutColumns + ` FROM payout_transactions WHERE withdrawal_id = $1 FOR UPDATE`
	sqlSelectPayoutByID      = `SELECT ` + payoutColumns + ` FROM payout_transactions WHERE withdrawal_id = $1`
	sqlSelectWithdrawal      = `
		SELECT tenant_id, tenant_user_id, amount, fee, receive_amount, wallet_address, status
		FROM withdrawals WHERE id = $1
	`
	sqlSetSigned = `
		UPDATE payout_transactions SET status = 'SIGNING', tx_hash = $2, broadcast_at = $3, updated_at = $3, expires_at = $4,
			vault_address = NULLIF($5, ''), chain_id = NULLIF($6::bigint, 0), next_attempt_at = NULL, queue_reason = NULL
		WHERE withdrawal_id = $1 AND status IN ('SIGNING', 'QUEUED') AND tx_hash = ''
	`
	sqlTransition = `
		UPDATE payout_transactions SET
			status = $3,
			broadcast_at = COALESCE($4, broadcast_at),
			confirmed_block = $5,
			failure_reason = $6,
			updated_at = $7,
			send_error = COALESCE($8, send_error),
			next_attempt_at = NULL,
			queue_reason = NULL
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
	// Every signed payout that may still consume the vault's daily limit; a FAILED one never moved funds.
	sqlSumSignedSince = `
		SELECT COALESCE(SUM(amount), 0) FROM payout_transactions
		WHERE broadcast_at >= $1 AND tx_hash <> '' AND status <> 'FAILED'
	`
	sqlInFlight = `SELECT ` + payoutColumns + ` FROM payout_transactions WHERE status IN ('SIGNING', 'BROADCAST') AND tx_hash <> ''`
	sqlQueue    = `
		UPDATE payout_transactions SET status = 'QUEUED', queue_reason = $2, next_attempt_at = $3,
			queued_since = COALESCE(queued_since, $4), updated_at = $4
		WHERE withdrawal_id = $1 AND status IN ('SIGNING', 'QUEUED') AND tx_hash = ''
	`
	sqlHoldVaultQueue = `
		UPDATE payout_transactions SET queue_reason = $1, next_attempt_at = $2
		WHERE status = 'QUEUED' AND queue_reason LIKE 'VAULT\_%'
	`
	sqlWakeVaultQueue = `
		UPDATE payout_transactions SET next_attempt_at = $1
		WHERE status = 'QUEUED' AND queue_reason LIKE 'VAULT\_%' AND next_attempt_at > $1
	`
	sqlQueueDue = ` FROM payout_transactions WHERE status = 'QUEUED' AND (next_attempt_at <= $1 OR queued_since <= $2)`
	sqlHasDue   = `SELECT EXISTS (SELECT 1` + sqlQueueDue + `)`
	// No SKIP LOCKED: skipping the oldest row would let a younger one overtake it.
	sqlNextQueued = `SELECT ` + payoutColumns + sqlQueueDue + ` ORDER BY queued_since, withdrawal_id LIMIT 1 FOR UPDATE`
	sqlQueueAhead = `
		SELECT ` + payoutColumns + ` FROM payout_transactions
		WHERE status = 'QUEUED' AND withdrawal_id <> $1
		  AND (queue_reason LIKE 'VAULT\_%' OR next_attempt_at <= $2)
		  AND ($3::timestamptz IS NULL OR (queued_since, withdrawal_id) < ($3, $1))
		ORDER BY queued_since, withdrawal_id
		LIMIT 1
	`
	sqlSignedSince = `
		SELECT withdrawal_id, to_address, amount FROM payout_transactions
		WHERE tx_hash <> '' AND broadcast_at >= $1
		ORDER BY broadcast_at, withdrawal_id
	`
	sqlSignerLock   = `SELECT pg_advisory_lock($1)`
	sqlSignerUnlock = `SELECT pg_advisory_unlock($1)`
)

// signerLockKey is the cluster-wide advisory lock that serializes nonce allocation for the hot wallet.
const signerLockKey int64 = 0x7a6e7478_70617931

// signerUnlockTimeout bounds the unlock, which must run even if the caller's ctx expired.
const signerUnlockTimeout = 5 * time.Second

// Transition moves a payout to Status if it is still in one of From.
type Transition struct {
	From           []string
	Status         string
	BroadcastAt    *time.Time
	ConfirmedBlock *int64
	FailureReason  *string
	SendError      *string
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
	// SetSigned moves an unsigned payout to SIGNING with its signed transfer, deadline and vault.
	SetSigned(ctx context.Context, withdrawalID uuid.UUID, tx entity.SignedTransfer, at time.Time) error
	Transition(ctx context.Context, withdrawalID uuid.UUID, t Transition) error
	// NextBroadcast locks the oldest payout to check (BROADCAST, or SIGNING with a hash idle since staleBefore); nil when none.
	NextBroadcast(ctx context.Context, before, staleBefore time.Time) (*entity.TrackedPayout, error)
	Touch(ctx context.Context, withdrawalID uuid.UUID, at time.Time) error
	FindByID(ctx context.Context, withdrawalID uuid.UUID) (*entity.TrackedPayout, error)
	// FindWithdrawal reads wallet-svc's own record, the source of truth for what may be paid.
	FindWithdrawal(ctx context.Context, withdrawalID uuid.UUID) (*entity.WithdrawalRecord, error)
	CountActive(ctx context.Context) (int, error)
	// SumSignedSince totals the gross amount of signed, not FAILED payouts broadcast at or after since.
	SumSignedSince(ctx context.Context, since time.Time) (decimal.Decimal, error)
	// InFlight lists signed payouts that the vault may not have paid yet.
	InFlight(ctx context.Context) ([]*entity.TrackedPayout, error)
	// Queue parks an unsigned payout until next; queued_since keeps the first time.
	Queue(ctx context.Context, withdrawalID uuid.UUID, reason string, next, at time.Time) error
	// HoldVaultQueue gives every payout waiting for the vault the same reason and next attempt, so they stay in order.
	HoldVaultQueue(ctx context.Context, reason string, next time.Time) error
	// WakeVaultQueue makes every payout waiting for the vault due at once.
	WakeVaultQueue(ctx context.Context, at time.Time) error
	// HasDueQueued reports whether NextQueued would find a payout.
	HasDueQueued(ctx context.Context, now, expiredBefore time.Time) (bool, error)
	// NextQueued locks the oldest queued payout that is due or queued since expiredBefore; nil when none.
	NextQueued(ctx context.Context, now, expiredBefore time.Time) (*entity.TrackedPayout, error)
	// QueuedAhead is the oldest payout this one must not overtake: older, and waiting for the vault or due by dueBy; nil when none.
	QueuedAhead(ctx context.Context, p *entity.TrackedPayout, dueBy time.Time) (*entity.TrackedPayout, error)
	// SignedSince lists every payout signed at or after since, whatever became of it.
	SignedSince(ctx context.Context, since time.Time) ([]entity.SignedPayout, error)
	// WithSignerLock runs fn under the cluster-wide signer lock so signing never interleaves across replicas.
	WithSignerLock(ctx context.Context, fn func(ctx context.Context) error) error
}

type payoutRepository struct {
	pool *pgxpool.Pool
	// signerSlot keeps at most one goroutine per process holding a pool connection while waiting for the lock.
	signerSlot chan struct{}
}

func NewPayoutRepository(pool *pgxpool.Pool) PayoutRepository {
	return &payoutRepository{pool: pool, signerSlot: make(chan struct{}, 1)}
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
		&p.ConfirmedBlock, &p.FailureReason, &p.UpdatedAt, &p.ExpiresAt, &p.VaultAddress, &p.ChainID,
		&p.QueuedSince, &p.NextAttemptAt, &p.QueueReason, &p.RequestID, &p.SendError)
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
		p.RecipientEmail, p.ToAddress, p.Amount, p.Fee, p.ReceiveAmount, p.UpdatedAt, p.RequestID); err != nil {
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

func (r *payoutRepository) SetSigned(ctx context.Context, withdrawalID uuid.UUID, tx entity.SignedTransfer, at time.Time) error {
	return r.mustAffect(r.exec(ctx).Exec(ctx, sqlSetSigned, withdrawalID, tx.TxHash, at, tx.ExpiresAt, tx.VaultAddress, tx.ChainID))
}

func (r *payoutRepository) Transition(ctx context.Context, withdrawalID uuid.UUID, t Transition) error {
	return r.mustAffect(r.exec(ctx).Exec(ctx, sqlTransition, withdrawalID, t.From, t.Status,
		t.BroadcastAt, t.ConfirmedBlock, t.FailureReason, t.At, t.SendError))
}

func (r *payoutRepository) NextBroadcast(ctx context.Context, before, staleBefore time.Time) (*entity.TrackedPayout, error) {
	return optionalPayout(r.exec(ctx).QueryRow(ctx, sqlNextBroadcast, before, staleBefore))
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

func (r *payoutRepository) FindWithdrawal(ctx context.Context, withdrawalID uuid.UUID) (*entity.WithdrawalRecord, error) {
	var w entity.WithdrawalRecord
	err := r.exec(ctx).QueryRow(ctx, sqlSelectWithdrawal, withdrawalID).
		Scan(&w.TenantID, &w.TenantUserID, &w.Amount, &w.Fee, &w.ReceiveAmount, &w.WalletAddress, &w.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrWithdrawalNotFound
	}
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func (r *payoutRepository) CountActive(ctx context.Context) (int, error) {
	var n int
	err := r.exec(ctx).QueryRow(ctx, sqlCountActive).Scan(&n)
	return n, err
}

func (r *payoutRepository) SumSignedSince(ctx context.Context, since time.Time) (decimal.Decimal, error) {
	var total decimal.Decimal
	err := r.exec(ctx).QueryRow(ctx, sqlSumSignedSince, since).Scan(&total)
	return total, err
}

func (r *payoutRepository) InFlight(ctx context.Context) ([]*entity.TrackedPayout, error) {
	rows, err := r.exec(ctx).Query(ctx, sqlInFlight)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*entity.TrackedPayout, error) { return scanPayout(row) })
}

func (r *payoutRepository) Queue(ctx context.Context, withdrawalID uuid.UUID, reason string, next, at time.Time) error {
	return r.mustAffect(r.exec(ctx).Exec(ctx, sqlQueue, withdrawalID, reason, next, at))
}

func (r *payoutRepository) HoldVaultQueue(ctx context.Context, reason string, next time.Time) error {
	_, err := r.exec(ctx).Exec(ctx, sqlHoldVaultQueue, reason, next)
	return err
}

func (r *payoutRepository) WakeVaultQueue(ctx context.Context, at time.Time) error {
	_, err := r.exec(ctx).Exec(ctx, sqlWakeVaultQueue, at)
	return err
}

func (r *payoutRepository) HasDueQueued(ctx context.Context, now, expiredBefore time.Time) (bool, error) {
	var due bool
	err := r.exec(ctx).QueryRow(ctx, sqlHasDue, now, expiredBefore).Scan(&due)
	return due, err
}

func (r *payoutRepository) NextQueued(ctx context.Context, now, expiredBefore time.Time) (*entity.TrackedPayout, error) {
	return optionalPayout(r.exec(ctx).QueryRow(ctx, sqlNextQueued, now, expiredBefore))
}

func (r *payoutRepository) QueuedAhead(ctx context.Context, p *entity.TrackedPayout, dueBy time.Time) (*entity.TrackedPayout, error) {
	return optionalPayout(r.exec(ctx).QueryRow(ctx, sqlQueueAhead, p.WithdrawalID, dueBy, p.QueuedSince))
}

func (r *payoutRepository) SignedSince(ctx context.Context, since time.Time) ([]entity.SignedPayout, error) {
	rows, err := r.exec(ctx).Query(ctx, sqlSignedSince, since)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[entity.SignedPayout])
}

func optionalPayout(row pgx.Row) (*entity.TrackedPayout, error) {
	p, err := scanPayout(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return p, err
}

func (r *payoutRepository) WithSignerLock(ctx context.Context, fn func(ctx context.Context) error) error {
	select {
	case r.signerSlot <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-r.signerSlot }()

	conn, err := r.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, sqlSignerLock, signerLockKey); err != nil {
		// The lock may have been granted before the error; closing the session releases it.
		_ = conn.Conn().Close(context.WithoutCancel(ctx))
		return err
	}
	defer func() {
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), signerUnlockTimeout)
		defer cancel()
		if _, err := conn.Exec(uctx, sqlSignerUnlock, signerLockKey); err != nil {
			_ = conn.Conn().Close(uctx)
		}
	}()
	return fn(ctx)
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
