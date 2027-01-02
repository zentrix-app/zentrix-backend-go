package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

var (
	ErrSettlementNotFound        = errors.New("settlement not found")
	ErrSettlementPaymentNotFound = errors.New("settlement payment not found")
	ErrDuplicateReference        = errors.New("this payment reference was already recorded for the broker")
)

const (
	querySettlementLock = `SELECT 1 FROM broker_settlements WHERE id = $1 FOR UPDATE`

	querySettlementFind = `
		SELECT s.id, s.tenant_id, t.code, s.cutoff, s.status, s.source, s.note, s.created_at, s.released_at, s.carried_usd,
		       x.expected, x.trades, x.clawbacks,
		       (SELECT COALESCE(SUM(amount_usd), 0) FROM broker_settlement_payments WHERE settlement_id = s.id)
		FROM broker_settlements s
		JOIN tenants t ON t.id = s.tenant_id
		CROSS JOIN LATERAL (
			SELECT COALESCE(SUM(rebate_usd), 0) AS expected,
			       COUNT(*) FILTER (WHERE type = '` + entity.TransactionTypeTrade + `') AS trades,
			       COUNT(*) FILTER (WHERE type = '` + entity.TransactionTypeClawback + `') AS clawbacks
			FROM transactions WHERE settlement_id = s.id
		) x
		WHERE s.id = $1
	`

	querySettlementPayments = `
		SELECT id, amount_usd, reference, note, paid_at, created_at, deposit_id
		FROM broker_settlement_payments
		WHERE settlement_id = $1
		ORDER BY created_at, id
	`

	querySettlementTake = `
		WITH taken AS (
			UPDATE transactions SET settlement_id = $2
			WHERE tenant_id = $1 AND settlement_id IS NULL AND close_time < $3 AND status = '` + entity.TransactionStatusProcessed + `'
			RETURNING rebate_usd
		)
		SELECT COALESCE(SUM(rebate_usd), 0) FROM taken
	`

	// Migration 000045 defines the free credit; carried_usd of a RELEASED settlement cancels out. Only settlements released by a
	// server older than migration 000058 are summed here.
	querySettlementCredit = `
		SELECT (SELECT COALESCE(SUM(p.amount_usd), 0) FROM broker_settlement_payments p JOIN broker_settlements s ON s.id = p.settlement_id
		        WHERE s.tenant_id = $1 AND s.status = '` + entity.SettlementStatusReleased + `')
		     - (SELECT COALESCE(SUM(COALESCE(s.settled_usd, (SELECT COALESCE(SUM(t.rebate_usd), 0) FROM transactions t WHERE t.settlement_id = s.id))), 0)
		        FROM broker_settlements s WHERE s.tenant_id = $1 AND s.status = '` + entity.SettlementStatusReleased + `')
		     - (SELECT COALESCE(SUM(carried_usd), 0) FROM broker_settlements
		        WHERE tenant_id = $1 AND status <> '` + entity.SettlementStatusReleased + `')
	`

	// Every writer locks wallets in member id order: a role can change, an id cannot.
	querySettlementUnhold = `
		WITH released AS (
			UPDATE commission_transactions c SET held = FALSE
			FROM transactions t
			WHERE t.settlement_id = $1 AND c.transaction_id = t.id AND c.held
			RETURNING c.beneficiary_tenant_user_id AS member, c.commission_amount AS amount
		)
		SELECT member, SUM(amount)
		FROM released
		GROUP BY member
		HAVING SUM(amount) <> 0
		ORDER BY member
	`

	querySettlementLockWallets = `
		SELECT w.id
		FROM unnest($2::uuid[]) WITH ORDINALITY AS m(member, ord)
		JOIN wallet_accounts w ON w.tenant_id = $1 AND w.tenant_user_id = m.member AND w.currency = $3
		ORDER BY m.ord
		FOR UPDATE OF w
	`

	querySettlementMoveHeld = `
		WITH moved AS (
			UPDATE wallet_accounts w
			SET available_balance = w.available_balance + m.amount,
			    held_balance = w.held_balance - m.amount,
			    row_version = w.row_version + 1,
			    updated_at = $6
			FROM unnest($2::uuid[], $3::text[]::numeric[]) AS m(member, amount)
			WHERE w.tenant_id = $1 AND w.tenant_user_id = m.member AND w.currency = $4
			RETURNING w.id, m.amount, w.available_balance, w.pending_balance, w.held_balance
		)
		INSERT INTO wallet_ledgers (` + ledgerColumns + `)
		SELECT gen_random_uuid(), $1::uuid, id, '` + entity.LedgerTypeCommissionRelease + `', amount, available_balance - amount, available_balance,
		       pending_balance, pending_balance, held_balance + amount, held_balance, '` + entity.LedgerRefSettlement + `', $5::uuid, $6::timestamptz
		FROM moved
	`
)

// HeldRelease is the net commission one member gets out of a settlement.
type HeldRelease struct {
	TenantUserID uuid.UUID
	Amount       decimal.Decimal
}

// SettlementRepository stores what brokers owe and pay; every write runs in the caller's transaction.
type SettlementRepository struct {
	db database.DBTX
}

func NewSettlementRepository(db database.DBTX) *SettlementRepository {
	return &SettlementRepository{db: db}
}

func (r *SettlementRepository) exec(ctx context.Context) database.DBTX {
	return database.ResolveExecutor(ctx, r.db, nil)
}

// LockTenant waits for running recalls of the tenant and keeps new ones out until commit; take it before any row lock.
func (r *SettlementRepository) LockTenant(ctx context.Context, tenantID uuid.UUID) error {
	_, err := r.exec(ctx).Exec(ctx, `SELECT pg_advisory_xact_lock(`+settlementLockKey+`)`, tenantID)
	return err
}

func (r *SettlementRepository) Lock(ctx context.Context, id uuid.UUID) error {
	_, err := r.exec(ctx).Exec(ctx, querySettlementLock, id)
	return err
}

func (r *SettlementRepository) Find(ctx context.Context, id uuid.UUID) (*entity.Settlement, error) {
	var s entity.Settlement
	err := r.exec(ctx).QueryRow(ctx, querySettlementFind, id).Scan(&s.ID, &s.TenantID, &s.TenantCode, &s.Cutoff, &s.Status, &s.Source, &s.Note,
		&s.CreatedAt, &s.ReleasedAt, &s.CarriedUsd, &s.ExpectedUsd, &s.TradeCount, &s.ClawbackCount, &s.PaidUsd)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrSettlementNotFound
	}
	if err != nil {
		return nil, err
	}
	s.OutstandingUsd = s.Outstanding()

	rows, err := r.exec(ctx).Query(ctx, querySettlementPayments, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	s.Payments = []entity.SettlementPayment{}
	for rows.Next() {
		var p entity.SettlementPayment
		if err := rows.Scan(&p.ID, &p.AmountUsd, &p.Reference, &p.Note, &p.PaidAt, &p.CreatedAt, &p.DepositID); err != nil {
			return nil, err
		}
		s.Payments = append(s.Payments, p)
	}
	return &s, rows.Err()
}

// TakeTransactions assigns every unsettled transaction closed before cutoff and returns their sum.
func (r *SettlementRepository) TakeTransactions(ctx context.Context, tenantID, settlementID uuid.UUID, cutoff time.Time) (decimal.Decimal, error) {
	var sum decimal.Decimal
	err := r.exec(ctx).QueryRow(ctx, querySettlementTake, tenantID, settlementID, cutoff).Scan(&sum)
	return sum, err
}

func (r *SettlementRepository) ReturnTransactions(ctx context.Context, id uuid.UUID) error {
	_, err := r.exec(ctx).Exec(ctx, `UPDATE transactions SET settlement_id = NULL WHERE settlement_id = $1`, id)
	return err
}

// FreeCredit is what the broker overpaid in released settlements and no other settlement uses. Hold LockTenant until the
// credit is assigned, so it is never spent twice.
func (r *SettlementRepository) FreeCredit(ctx context.Context, tenantID uuid.UUID) (decimal.Decimal, error) {
	var credit decimal.Decimal
	err := r.exec(ctx).QueryRow(ctx, querySettlementCredit, tenantID).Scan(&credit)
	return credit, err
}

// Create stores an open settlement; adminID is nil when the server made it.
func (r *SettlementRepository) Create(ctx context.Context, s *entity.Settlement, adminID *uuid.UUID) error {
	_, err := r.exec(ctx).Exec(ctx, `
		INSERT INTO broker_settlements (id, tenant_id, cutoff, source, carried_usd, note, created_by) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		s.ID, s.TenantID, s.Cutoff, s.Source, s.CarriedUsd, s.Note, adminID)
	return err
}

func (r *SettlementRepository) Delete(ctx context.Context, id uuid.UUID) error {
	_, err := r.exec(ctx).Exec(ctx, `DELETE FROM broker_settlements WHERE id = $1`, id)
	return err
}

// ReferenceUsed expects a normalized reference; older rows were stored as typed.
func (r *SettlementRepository) ReferenceUsed(ctx context.Context, tenantID uuid.UUID, reference string) (bool, error) {
	var used bool
	err := r.exec(ctx).QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM broker_settlement_payments WHERE tenant_id = $1 AND UPPER(REGEXP_REPLACE(reference, '\s', '', 'g')) = $2)`, tenantID, reference).Scan(&used)
	return used, err
}

// AddPayment books money on a settlement; adminID is nil for a transfer read from the chain.
func (r *SettlementRepository) AddPayment(ctx context.Context, s *entity.Settlement, p entity.SettlementPayment, adminID *uuid.UUID) error {
	_, err := r.exec(ctx).Exec(ctx, `
		INSERT INTO broker_settlement_payments (settlement_id, tenant_id, amount_usd, reference, note, paid_at, recorded_by, deposit_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, s.ID, s.TenantID, p.AmountUsd, p.Reference, p.Note, p.PaidAt, adminID, p.DepositID)
	if database.IsUniqueViolation(err) {
		return ErrDuplicateReference
	}
	return err
}

func (r *SettlementRepository) DeletePayment(ctx context.Context, settlementID, paymentID uuid.UUID) error {
	_, err := r.exec(ctx).Exec(ctx, `DELETE FROM broker_settlement_payments WHERE settlement_id = $1 AND id = $2`, settlementID, paymentID)
	return err
}

// Release makes the settlement's held commission available, moves its platform fee into Zentrix's wallet and marks it
// RELEASED. It returns what each member got and the fee. The caller holds LockTenant and the settlement lock, so no recall
// changes the sums meanwhile.
func (r *SettlementRepository) Release(ctx context.Context, s *entity.Settlement, currency string) ([]HeldRelease, decimal.Decimal, error) {
	db := r.exec(ctx)
	var fee decimal.Decimal
	if err := db.QueryRow(ctx, queryPlatformFreeFee, s.ID).Scan(&fee); err != nil {
		return nil, fee, err
	}
	// A held recall is always settled with its trade and never takes more than that trade's fee, so this is a broken book.
	if fee.IsNegative() {
		return nil, fee, fmt.Errorf("%w: settlement %s has a platform fee of %s", ErrBalanceInvariant, s.ID, fee)
	}
	rows, err := db.Query(ctx, querySettlementUnhold, s.ID)
	if err != nil {
		return nil, fee, err
	}
	releases, err := pgx.CollectRows(rows, pgx.RowToStructByPos[HeldRelease])
	if err != nil {
		return nil, fee, err
	}

	members, amounts := make([]uuid.UUID, len(releases)), make([]string, len(releases))
	for i, m := range releases {
		members[i], amounts[i] = m.TenantUserID, m.Amount.String()
	}
	if len(releases) > 0 {
		if _, err := db.Exec(ctx, querySettlementLockWallets, s.TenantID, members, currency); err != nil {
			return nil, fee, err
		}
		// Read after the locks, so ledger rows sort in chain order.
		tag, err := db.Exec(ctx, querySettlementMoveHeld, s.TenantID, members, amounts, currency, s.ID, time.Now().UTC())
		if err != nil {
			return nil, fee, mapWalletWriteError(err)
		}
		if tag.RowsAffected() != int64(len(releases)) {
			return nil, fee, fmt.Errorf("%w: %d of %d wallets released", ErrBalanceInvariant, tag.RowsAffected(), len(releases))
		}
	}
	if _, err := db.Exec(ctx, `UPDATE broker_settlements SET status = $2, released_at = $3, settled_usd = $4 WHERE id = $1`,
		s.ID, entity.SettlementStatusReleased, time.Now().UTC(), s.ExpectedUsd); err != nil {
		return nil, fee, err
	}
	if fee.IsPositive() {
		err = postPlatform(ctx, db, platformPosting{kind: entity.PlatformLedgerFee, amount: fee, tenant: &s.TenantID, settlement: &s.ID})
	}
	return releases, fee, err
}
