package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

var (
	ErrTenantNotFound       = errors.New("tenant not found")
	ErrBrokerWalletTaken    = errors.New("this wallet already belongs to a broker")
	ErrBrokerWalletNotFound = errors.New("broker wallet not found")
	ErrDepositNotFound      = errors.New("deposit not found")
	ErrDepositState         = errors.New("the deposit already belongs to a broker or was already changed")
)

// minUnknownDeposit keeps the dust that strangers send to every known address out of the list.
const minUnknownDeposit = 1

const (
	// unsettledBefore is what TakeTransactions would take.
	unsettledBefore = `FROM transactions WHERE tenant_id = $1 AND settlement_id IS NULL AND close_time < $2 AND status = '` + entity.TransactionStatusProcessed + `'`

	// txDays are the statement days of transactions: a trade is listed on the UTC day it closed, a clawback on the day it arrived.
	txDays = `SELECT DISTINCT ((CASE WHEN type = '` + entity.TransactionTypeClawback + `' THEN received_at ELSE close_time END) AT TIME ZONE 'UTC')::date::text AS day `

	// The newest close time up to which the money covers everything unsettled. Trades closed at the same moment stay together,
	// and clawbacks of released trades keep their old close time, so they are netted first.
	queryFundedCutoff = `
		SELECT MAX(close_time) FROM (
			SELECT close_time, SUM(SUM(rebate_usd)) OVER (ORDER BY close_time) AS running
			FROM transactions
			WHERE tenant_id = $1 AND settlement_id IS NULL AND status = '` + entity.TransactionStatusProcessed + `'
			GROUP BY close_time
		) x
		WHERE running > 0 AND running <= $2
	`

	queryAutomationTenants = `
		SELECT r.tenant_id FROM settlement_rules r JOIN tenants t ON t.id = r.tenant_id
		WHERE r.mode <> '` + string(entity.SettlementModeManual) + `' AND t.status = 'ACTIVE'
		UNION
		SELECT w.tenant_id FROM broker_deposits d JOIN broker_wallets w ON w.address = d.from_address
		WHERE d.tenant_id IS NULL AND d.ignored_at IS NULL
		UNION
		SELECT tenant_id FROM broker_deposits WHERE remaining_usd > 0 AND tenant_id IS NOT NULL
	`

	queryClaimDeposits = `
		UPDATE broker_deposits d SET tenant_id = w.tenant_id
		FROM broker_wallets w
		WHERE w.tenant_id = $1 AND w.address = d.from_address AND d.tenant_id IS NULL AND d.ignored_at IS NULL
		RETURNING d.id
	`
	// An admin may have typed the transfer in before it was read.
	queryLinkTypedPayments = `
		UPDATE broker_settlement_payments p SET deposit_id = d.id
		FROM broker_deposits d
		WHERE d.id = ANY($1) AND p.tenant_id = d.tenant_id AND p.deposit_id IS NULL AND LOWER(REGEXP_REPLACE(p.reference, '\s', '', 'g')) = d.tx_hash
	`
	queryUseTypedPayments = `
		UPDATE broker_deposits d SET remaining_usd = GREATEST(0, d.amount_usd - p.paid)
		FROM (SELECT deposit_id, SUM(amount_usd) AS paid FROM broker_settlement_payments WHERE deposit_id = ANY($1) GROUP BY deposit_id) p
		WHERE d.id = p.deposit_id
	`
)

// LastScannedBlock returns 0 for a treasury that was never read.
func (r *SettlementRepository) LastScannedBlock(ctx context.Context, a contracts.DepositAccount) (block int64, err error) {
	err = r.exec(ctx).QueryRow(ctx, `SELECT COALESCE((SELECT last_block FROM deposit_cursors WHERE chain_id = $1 AND token = $2 AND treasury = $3), 0)`,
		a.ChainID, a.Token, a.Treasury).Scan(&block)
	return block, err
}

// SaveScan stores what was read after block after, unless another server already moved on; run it in a transaction.
func (r *SettlementRepository) SaveScan(ctx context.Context, a contracts.DepositAccount, after int64, scan contracts.DepositScan) error {
	db := r.exec(ctx)
	tag, err := db.Exec(ctx, `
		INSERT INTO deposit_cursors AS c (chain_id, token, treasury, last_block) VALUES ($1, $2, $3, $4)
		ON CONFLICT (chain_id, token, treasury) DO UPDATE SET last_block = EXCLUDED.last_block, checked_at = NOW() WHERE c.last_block = $5`,
		a.ChainID, a.Token, a.Treasury, scan.To, after)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	for _, d := range scan.Deposits {
		if _, err := db.Exec(ctx, `
			INSERT INTO broker_deposits (chain_id, token, treasury, tx_hash, log_index, block_number, from_address, amount_usd, remaining_usd, received_at)
			SELECT $1, $2, $3, $4, $5, $6, $7::varchar, $8::numeric, $8::numeric, $9
			WHERE $8::numeric >= $10 OR EXISTS (SELECT 1 FROM broker_wallets WHERE address = $7::varchar)
			ON CONFLICT (chain_id, tx_hash, log_index) DO NOTHING`,
			a.ChainID, a.Token, a.Treasury, d.TxHash, d.LogIndex, d.Block, d.From, d.Amount, d.At, minUnknownDeposit); err != nil {
			return err
		}
	}
	return nil
}

// AutomationTenants lists the brokers that may need a settlement, a release or a deposit assigned.
func (r *SettlementRepository) AutomationTenants(ctx context.Context) ([]uuid.UUID, error) {
	rows, err := r.exec(ctx).Query(ctx, queryAutomationTenants)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

func (r *SettlementRepository) Rule(ctx context.Context, tenantID uuid.UUID) (*entity.SettlementRule, error) {
	rule := entity.SettlementRule{TenantID: tenantID}
	err := r.exec(ctx).QueryRow(ctx, `
		SELECT COALESCE(r.mode, '`+string(entity.SettlementModeManual)+`'), t.status = 'ACTIVE', r.last_cutoff, r.blocked_date::text
		FROM tenants t LEFT JOIN settlement_rules r ON r.tenant_id = t.id WHERE t.id = $1`, tenantID).
		Scan(&rule.Mode, &rule.Active, &rule.LastCutoff, &rule.BlockedDate)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTenantNotFound
	}
	return &rule, err
}

func (r *SettlementRepository) SetMode(ctx context.Context, tenantID uuid.UUID, mode entity.SettlementMode, adminID uuid.UUID) error {
	_, err := r.exec(ctx).Exec(ctx, `
		INSERT INTO settlement_rules (tenant_id, mode, updated_by) VALUES ($1, $2, $3)
		ON CONFLICT (tenant_id) DO UPDATE SET mode = EXCLUDED.mode, updated_by = EXCLUDED.updated_by, updated_at = NOW(), blocked_date = NULL`,
		tenantID, mode, adminID)
	return err
}

func (r *SettlementRepository) SetLastCutoff(ctx context.Context, tenantID uuid.UUID, cutoff time.Time) error {
	_, err := r.exec(ctx).Exec(ctx, `UPDATE settlement_rules SET last_cutoff = $2 WHERE tenant_id = $1`, tenantID, cutoff)
	return err
}

func (r *SettlementRepository) SetBlockedDate(ctx context.Context, tenantID uuid.UUID, day *string) error {
	_, err := r.exec(ctx).Exec(ctx, `UPDATE settlement_rules SET blocked_date = $2::date WHERE tenant_id = $1`, tenantID, day)
	return err
}

// ClaimDeposits gives the broker the transfers its wallets sent. The caller holds LockTenant.
func (r *SettlementRepository) ClaimDeposits(ctx context.Context, tenantID uuid.UUID) error {
	db := r.exec(ctx)
	rows, err := db.Query(ctx, queryClaimDeposits, tenantID)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil || len(ids) == 0 {
		return err
	}
	if _, err := db.Exec(ctx, queryLinkTypedPayments, ids); err != nil {
		return err
	}
	_, err = db.Exec(ctx, queryUseTypedPayments, ids)
	return err
}

// WaitingDeposits returns the broker's unused money, oldest first. The caller holds LockTenant.
func (r *SettlementRepository) WaitingDeposits(ctx context.Context, tenantID uuid.UUID) ([]entity.WaitingDeposit, error) {
	rows, err := r.exec(ctx).Query(ctx, `
		SELECT id, tx_hash, remaining_usd, received_at FROM broker_deposits WHERE tenant_id = $1 AND remaining_usd > 0 ORDER BY received_at, id`, tenantID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[entity.WaitingDeposit])
}

// UseDeposit takes amount out of a deposit; the table refuses more than is left.
func (r *SettlementRepository) UseDeposit(ctx context.Context, id uuid.UUID, amount decimal.Decimal) error {
	_, err := r.exec(ctx).Exec(ctx, `UPDATE broker_deposits SET remaining_usd = remaining_usd - $2 WHERE id = $1`, id, amount)
	return err
}

// IsDeposit tells whether reference is the hash of a transfer the server read by itself.
func (r *SettlementRepository) IsDeposit(ctx context.Context, reference string) (known bool, err error) {
	err = r.exec(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM broker_deposits WHERE tx_hash = LOWER($1) AND ignored_at IS NULL)`, reference).Scan(&known)
	return known, err
}

func (r *SettlementRepository) OpenSettlements(ctx context.Context, tenantID uuid.UUID) ([]uuid.UUID, error) {
	rows, err := r.exec(ctx).Query(ctx, `
		SELECT id FROM broker_settlements WHERE tenant_id = $1 AND status = '`+entity.SettlementStatusOpen+`' ORDER BY cutoff, created_at, id`, tenantID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

func (r *SettlementRepository) UnsettledSum(ctx context.Context, tenantID uuid.UUID, cutoff time.Time) (sum decimal.Decimal, err error) {
	err = r.exec(ctx).QueryRow(ctx, `SELECT COALESCE(SUM(rebate_usd), 0) `+unsettledBefore, tenantID, cutoff).Scan(&sum)
	return sum, err
}

func (r *SettlementRepository) UnsettledDays(ctx context.Context, tenantID uuid.UUID, cutoff time.Time) ([]string, error) {
	return r.days(ctx, txDays+unsettledBefore+` ORDER BY day`, tenantID, cutoff)
}

func (r *SettlementRepository) SettlementDays(ctx context.Context, id uuid.UUID) ([]string, error) {
	return r.days(ctx, txDays+`FROM transactions WHERE settlement_id = $1 ORDER BY day`, id)
}

func (r *SettlementRepository) days(ctx context.Context, sql string, args ...any) ([]string, error) {
	rows, err := r.exec(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// FundedCutoff returns the cutoff of the largest settlement funds can pay; nil when it covers none.
func (r *SettlementRepository) FundedCutoff(ctx context.Context, tenantID uuid.UUID, funds decimal.Decimal) (*time.Time, error) {
	var last *time.Time
	if err := r.exec(ctx).QueryRow(ctx, queryFundedCutoff, tenantID, funds).Scan(&last); err != nil || last == nil {
		return nil, err
	}
	cutoff := last.UTC().Add(time.Microsecond) // cutoffs are exclusive
	return &cutoff, nil
}

// RealtimeSince returns when the last realtime settlement was made and whether money came in after it.
func (r *SettlementRepository) RealtimeSince(ctx context.Context, tenantID uuid.UUID) (last time.Time, newMoney bool, err error) {
	err = r.exec(ctx).QueryRow(ctx, `
		SELECT x.at, EXISTS (SELECT 1 FROM broker_deposits WHERE tenant_id = $1 AND remaining_usd > 0 AND created_at > x.at)
		FROM (SELECT COALESCE(MAX(created_at), 'epoch'::timestamptz) AS at FROM broker_settlements
		      WHERE tenant_id = $1 AND source = '`+entity.SettlementSourceRealtime+`') x`, tenantID).Scan(&last, &newMoney)
	return last, newMoney, err
}

// ReleasedToday returns the members who already got money from another settlement this UTC day.
func (r *SettlementRepository) ReleasedToday(ctx context.Context, settlementID uuid.UUID, members []uuid.UUID) (map[uuid.UUID]bool, error) {
	rows, err := r.exec(ctx).Query(ctx, `
		SELECT DISTINCT w.tenant_user_id FROM wallet_accounts w JOIN wallet_ledgers l ON l.wallet_account_id = w.id
		WHERE w.tenant_user_id = ANY($1) AND l.type = '`+entity.LedgerTypeCommissionRelease+`' AND l.reference_id <> $2 AND l.created_at >= $3`,
		members, settlementID, time.Now().UTC().Truncate(24*time.Hour))
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	done := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		done[id] = true
	}
	return done, err
}

func (r *SettlementRepository) AddBrokerWallet(ctx context.Context, tenantID uuid.UUID, address, label string, adminID uuid.UUID) (*entity.BrokerWallet, error) {
	w := entity.BrokerWallet{TenantID: tenantID, Address: address, Label: label}
	err := r.exec(ctx).QueryRow(ctx, `
		INSERT INTO broker_wallets (tenant_id, address, label, created_by) VALUES ($1, $2, $3, $4) RETURNING id, created_at`,
		tenantID, address, label, adminID).Scan(&w.ID, &w.CreatedAt)
	switch {
	case database.IsUniqueViolation(err):
		return nil, ErrBrokerWalletTaken
	case database.IsForeignKeyViolation(err):
		return nil, ErrTenantNotFound
	}
	return &w, err
}

func (r *SettlementRepository) DeleteBrokerWallet(ctx context.Context, id uuid.UUID) (*entity.BrokerWallet, error) {
	w := entity.BrokerWallet{ID: id}
	err := r.exec(ctx).QueryRow(ctx, `DELETE FROM broker_wallets WHERE id = $1 RETURNING tenant_id, address, label, created_at`, id).
		Scan(&w.TenantID, &w.Address, &w.Label, &w.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrBrokerWalletNotFound
	}
	return &w, err
}

// SetDepositIgnored hides a transfer that is no broker's payment, or takes that back; it returns the transfer's hash.
func (r *SettlementRepository) SetDepositIgnored(ctx context.Context, id uuid.UUID, ignored bool, reason string) (hash string, err error) {
	err = r.exec(ctx).QueryRow(ctx, `
		UPDATE broker_deposits SET ignored_at = CASE WHEN $2 THEN NOW() END, ignore_reason = $3
		WHERE id = $1 AND tenant_id IS NULL AND (ignored_at IS NULL) = $2 RETURNING tx_hash`, id, ignored, reason).Scan(&hash)
	if !errors.Is(err, pgx.ErrNoRows) {
		return hash, err
	}
	var exists bool
	if err := r.exec(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM broker_deposits WHERE id = $1)`, id).Scan(&exists); err != nil {
		return "", err
	}
	if exists {
		return "", ErrDepositState
	}
	return "", ErrDepositNotFound
}
