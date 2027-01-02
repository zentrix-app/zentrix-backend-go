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
	ErrPlatformFeeRateNotFound  = errors.New("no platform fee rate is set for this symbol")
	ErrPlatformBalanceTooLow    = errors.New("the amount is larger than the balance of the platform wallet")
	ErrDuplicateTransfer        = errors.New("a transfer with this transaction hash was already recorded")
	ErrPlatformTransferNotFound = errors.New("platform transfer not found")
	ErrPlatformTransferVoided   = errors.New("the platform transfer was already voided")
)

const (
	platformRateColumns     = `id, tenant_id, symbol, usd_per_lot, effective_from`
	platformTransferColumns = `id, amount_usd, to_address, tx_hash, note, transferred_at, created_at, voided_at, void_reason`

	queryPlatformRateAt = `
		SELECT usd_per_lot FROM platform_fee_rates
		WHERE tenant_id = $1 AND symbol IN (UPPER(BTRIM($2)), '` + entity.PlatformFeeDefaultSymbol + `')
		  AND effective_from <= $3 AND (effective_to IS NULL OR effective_to > $3)
		ORDER BY symbol = '` + entity.PlatformFeeDefaultSymbol + `' LIMIT 1
	`

	queryPlatformRateCurrent = `
		SELECT ` + platformRateColumns + ` FROM platform_fee_rates WHERE tenant_id = $1 AND symbol = UPPER(BTRIM($2)) AND effective_to IS NULL
	`

	// The database clock orders the periods whichever server changes them; a period lasts at least a microsecond.
	queryPlatformRateNextStart = `
		SELECT GREATEST(clock_timestamp(), MAX(COALESCE(effective_to, effective_from + INTERVAL '1 microsecond')))
		FROM platform_fee_rates WHERE tenant_id = $1 AND symbol = UPPER(BTRIM($2))
	`

	queryPlatformRateCreate = `
		INSERT INTO platform_fee_rates (tenant_id, symbol, usd_per_lot, effective_from, created_by) VALUES ($1, UPPER(BTRIM($2)), $3, $4, $5)
		RETURNING ` + platformRateColumns

	queryPlatformFreeFee = `
		WITH freed AS (
			UPDATE transactions SET platform_fee_held = FALSE WHERE settlement_id = $1 AND platform_fee_held RETURNING platform_fee_usd
		)
		SELECT COALESCE(SUM(platform_fee_usd), 0) FROM freed
	`

	// The row lock on the balance also orders seq, so balance_after is the running sum. $7 refuses to go below zero.
	queryPlatformPost = `
		WITH w AS (
			UPDATE platform_wallet SET balance_usd = balance_usd + $2::numeric, updated_at = clock_timestamp()
			WHERE NOT $7::boolean OR balance_usd + $2::numeric >= 0
			RETURNING balance_usd
		)
		INSERT INTO platform_ledgers (type, amount_usd, balance_after, tenant_id, settlement_id, transaction_id, transfer_id, created_at)
		SELECT $1, $2::numeric, w.balance_usd, $3, $4, $5, $6, clock_timestamp() FROM w
	`
)

// PlatformRepository stores Zentrix's fee rates and its own wallet; every write runs in the caller's transaction. Lock the
// wallet after every other row: it is shared by all brokers.
type PlatformRepository struct {
	db database.DBTX
}

func NewPlatformRepository(db database.DBTX) *PlatformRepository {
	return &PlatformRepository{db: db}
}

func (r *PlatformRepository) exec(ctx context.Context) database.DBTX {
	return database.ResolveExecutor(ctx, r.db, nil)
}

func scanPlatformRate(row rowScanner) (*entity.PlatformFeeRate, error) {
	var x entity.PlatformFeeRate
	if err := row.Scan(&x.ID, &x.TenantID, &x.Symbol, &x.UsdPerLot, &x.EffectiveFrom); err != nil {
		return nil, err
	}
	return &x, nil
}

func scanPlatformTransfer(row rowScanner) (*entity.PlatformTransfer, error) {
	var t entity.PlatformTransfer
	if err := row.Scan(&t.ID, &t.AmountUsd, &t.ToAddress, &t.TxHash, &t.Note, &t.TransferredAt, &t.CreatedAt, &t.VoidedAt, &t.VoidReason); err != nil {
		return nil, err
	}
	return &t, nil
}

// RateAt is the fee per lot of a trade closed at closeTime: the symbol's own rate, else the broker's default, else nil.
func (r *PlatformRepository) RateAt(ctx context.Context, tenantID uuid.UUID, symbol string, closeTime time.Time) (*decimal.Decimal, error) {
	var rate decimal.Decimal
	err := r.exec(ctx).QueryRow(ctx, queryPlatformRateAt, tenantID, symbol, closeTime).Scan(&rate)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &rate, nil
}

func (r *PlatformRepository) CurrentRate(ctx context.Context, tenantID uuid.UUID, symbol string) (*entity.PlatformFeeRate, error) {
	rate, err := scanPlatformRate(r.exec(ctx).QueryRow(ctx, queryPlatformRateCurrent, tenantID, symbol))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrPlatformFeeRateNotFound
	}
	return rate, err
}

// NextRateStart is now, or just after the last period of the symbol when that ends later. The caller holds LockTree.
func (r *PlatformRepository) NextRateStart(ctx context.Context, tenantID uuid.UUID, symbol string) (at time.Time, err error) {
	err = r.exec(ctx).QueryRow(ctx, queryPlatformRateNextStart, tenantID, symbol).Scan(&at)
	return at, err
}

func (r *PlatformRepository) EndRate(ctx context.Context, id uuid.UUID, at time.Time) error {
	_, err := r.exec(ctx).Exec(ctx, `UPDATE platform_fee_rates SET effective_to = $2 WHERE id = $1`, id, at)
	return err
}

func (r *PlatformRepository) CreateRate(ctx context.Context, tenantID uuid.UUID, symbol string, usdPerLot decimal.Decimal, from time.Time, adminID uuid.UUID) (*entity.PlatformFeeRate, error) {
	rate, err := scanPlatformRate(r.exec(ctx).QueryRow(ctx, queryPlatformRateCreate, tenantID, symbol, usdPerLot, from, adminID))
	if database.IsForeignKeyViolation(err) {
		return nil, ErrTenantNotFound
	}
	return rate, err
}

// platformPosting is one signed ledger row; exactly one of the references is set.
type platformPosting struct {
	kind                                  string
	amount                                decimal.Decimal
	tenant, settlement, trade, transferID *uuid.UUID
	// keepPositive refuses a posting the balance does not cover.
	keepPositive bool
}

func postPlatform(ctx context.Context, db database.DBTX, p platformPosting) error {
	tag, err := db.Exec(ctx, queryPlatformPost, p.kind, p.amount, p.tenant, p.settlement, p.trade, p.transferID, p.keepPositive)
	if err != nil {
		return fmt.Errorf("post %s to the platform wallet: %w", p.kind, err)
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	if p.keepPositive {
		return ErrPlatformBalanceTooLow
	}
	return fmt.Errorf("%w: the platform wallet row is missing", ErrBalanceInvariant)
}

// PostRecall takes the fee of a recalled trade back out of the wallet, which may go negative.
func (r *PlatformRepository) PostRecall(ctx context.Context, clawback *entity.Transaction) error {
	return postPlatform(ctx, r.exec(ctx), platformPosting{
		kind: entity.PlatformLedgerClawback, amount: clawback.PlatformFeeUsd, tenant: &clawback.TenantID, trade: &clawback.ID,
	})
}

// RecordTransfer books t out of the wallet; the balance must cover it.
func (r *PlatformRepository) RecordTransfer(ctx context.Context, t entity.PlatformTransfer, adminID uuid.UUID) (*entity.PlatformTransfer, error) {
	db := r.exec(ctx)
	// Inserted before the wallet is locked, so a transfer recorded twice is reported as such even when the balance is used up.
	saved, err := scanPlatformTransfer(db.QueryRow(ctx, `
		INSERT INTO platform_transfers (amount_usd, to_address, tx_hash, note, transferred_at, recorded_by) VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING `+platformTransferColumns, t.AmountUsd, t.ToAddress, t.TxHash, t.Note, t.TransferredAt, adminID))
	if database.IsUniqueViolation(err) {
		return nil, ErrDuplicateTransfer
	}
	if err != nil {
		return nil, err
	}
	return saved, postPlatform(ctx, db, platformPosting{
		kind: entity.PlatformLedgerTransfer, amount: saved.AmountUsd.Neg(), transferID: &saved.ID, keepPositive: true,
	})
}

// VoidTransfer puts the money of a mistyped transfer back.
func (r *PlatformRepository) VoidTransfer(ctx context.Context, id uuid.UUID, reason string, adminID uuid.UUID) (*entity.PlatformTransfer, error) {
	db := r.exec(ctx)
	t, err := scanPlatformTransfer(db.QueryRow(ctx, `SELECT `+platformTransferColumns+` FROM platform_transfers WHERE id = $1 FOR UPDATE`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrPlatformTransferNotFound
	}
	if err != nil {
		return nil, err
	}
	if t.VoidedAt != nil {
		return nil, ErrPlatformTransferVoided
	}
	if t, err = scanPlatformTransfer(db.QueryRow(ctx, `
		UPDATE platform_transfers SET voided_at = clock_timestamp(), voided_by = $2, void_reason = $3 WHERE id = $1
		RETURNING `+platformTransferColumns, id, adminID, reason)); err != nil {
		return nil, err
	}
	return t, postPlatform(ctx, db, platformPosting{kind: entity.PlatformLedgerTransferVoid, amount: t.AmountUsd, transferID: &t.ID})
}
