package repository

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

type SettlementPayment struct {
	ID        uuid.UUID       `json:"id"`
	AmountUSD decimal.Decimal `json:"amount_usd"`
	Reference string          `json:"reference"`
	Note      string          `json:"note"`
	PaidAt    time.Time       `json:"paid_at"`
	CreatedAt time.Time       `json:"created_at"`
	// DepositID is set when the server read the payment from the chain; Reference is then the transaction hash in capitals.
	DepositID *uuid.UUID `json:"deposit_id"`
}

// Settlement is what a broker owes for the trades closed before Cutoff that no earlier settlement took.
type Settlement struct {
	ID         uuid.UUID `json:"id"`
	TenantID   uuid.UUID `json:"tenant_id"`
	TenantCode string    `json:"tenant_code"`
	Cutoff     time.Time `json:"cutoff"`
	Status     string    `json:"status"`
	// Source is MANUAL for an admin, SCHEDULE and REALTIME for the broker's settlement rule.
	Source string `json:"source" enums:"MANUAL,SCHEDULE,REALTIME"`
	// ExpectedUSD is the live sum of the settlement's transactions, so a clawback before payment lowers it.
	ExpectedUSD decimal.Decimal `json:"expected_usd"`
	// PlatformFeeUSD is Zentrix's part of ExpectedUSD, held or released; present only for SUPER_ADMIN.
	PlatformFeeUSD *decimal.Decimal `json:"platform_fee_usd,omitempty"`
	// Shares says which members get the rest of ExpectedUSD.
	Shares RoleShares `json:"shares"`
	// ReleaseUSD moves from held to available when the settlement is released, or did so. It is
	// the sum of Shares - AlreadyAvailableUSD + RecalledReleasedUSD.
	ReleaseUSD decimal.Decimal `json:"release_usd"`
	// AlreadyAvailableUSD is commission from before the holding step, which members could withdraw from the start.
	AlreadyAvailableUSD decimal.Decimal `json:"already_available_usd"`
	// RecalledReleasedUSD was recalled from an earlier settlement's released money, so members already lost it.
	RecalledReleasedUSD decimal.Decimal `json:"recalled_released_usd"`
	// CarriedUSD is credit from earlier overpaid settlements that pays part of this one.
	CarriedUSD     decimal.Decimal     `json:"carried_usd"`
	PaidUSD        decimal.Decimal     `json:"paid_usd"`
	OutstandingUSD decimal.Decimal     `json:"outstanding_usd"`
	TradeCount     int64               `json:"trade_count"`
	ClawbackCount  int64               `json:"clawback_count"`
	Note           string              `json:"note"`
	CreatedAt      time.Time           `json:"created_at"`
	ReleasedAt     *time.Time          `json:"released_at"`
	Payments       []SettlementPayment `json:"payments"`
}

// ListSettlements returns broker settlements, newest first; transactions are summed only for the page.
func (r *Repository) ListSettlements(ctx context.Context, f Filter) ([]Settlement, int64, error) {
	w := &where{}
	w.scope("s.tenant_id", f)
	if f.Status != "" {
		w.add("s.status = %s", f.Status)
	}
	var total int64
	if err := r.q(ctx).QueryRow(ctx, "SELECT COUNT(*) FROM broker_settlements s "+w.sql(), w.args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	list, err := collect(ctx, r, `
		WITH page AS (SELECT s.* FROM broker_settlements s `+w.sql()+` ORDER BY s.created_at DESC, s.id `+w.page(f)+`)
		SELECT p.id, p.tenant_id, t.code, p.cutoff, p.status, p.source, x.expected, x.fee, p.carried_usd, x.trades, x.clawbacks, p.note, p.created_at, p.released_at,
		       c.f0, c.f1, c.f2, c.recalled,
		       c.held + (SELECT COALESCE(SUM(l.amount), 0) FROM wallet_ledgers l
		                 WHERE l.reference_type = 'SETTLEMENT' AND l.reference_id = p.id AND l.type = 'COMMISSION_RELEASE')
		FROM page p
		JOIN tenants t ON t.id = p.tenant_id
		CROSS JOIN LATERAL (
		  SELECT COALESCE(SUM(rebate_usd), 0) AS expected, COALESCE(SUM(platform_fee_usd), 0) AS fee, COUNT(*) FILTER (WHERE type = 'TRADE') AS trades,
		         COUNT(*) FILTER (WHERE type = 'CLAWBACK') AS clawbacks
		  FROM transactions WHERE settlement_id = p.id) x
		CROSS JOIN LATERAL (
		  SELECT `+roleShares+`, COALESCE(SUM(ct.commission_amount) FILTER (WHERE ct.held), 0) AS held,
		         -- A recall of held money stays in its trade's settlement
		         COALESCE(SUM(-ct.commission_amount) FILTER (WHERE o.id IS NOT NULL AND o.settlement_id IS DISTINCT FROM cx.settlement_id), 0) AS recalled
		  FROM transactions cx
		  JOIN commission_transactions ct ON ct.transaction_id = cx.id
		  LEFT JOIN transactions o ON o.id = cx.original_transaction_id
		  WHERE cx.settlement_id = p.id) c
		ORDER BY p.created_at DESC, p.id`, w.args, func(row pgx.CollectableRow) (Settlement, error) {
		s := Settlement{Payments: []SettlementPayment{}}
		var fee decimal.Decimal
		err := row.Scan(&s.ID, &s.TenantID, &s.TenantCode, &s.Cutoff, &s.Status, &s.Source, &s.ExpectedUSD, &fee, &s.CarriedUSD, &s.TradeCount, &s.ClawbackCount,
			&s.Note, &s.CreatedAt, &s.ReleasedAt, &s.Shares.F0USD, &s.Shares.F1USD, &s.Shares.F2USD, &s.RecalledReleasedUSD, &s.ReleaseUSD)
		if f.PlatformFee {
			s.PlatformFeeUSD = &fee
		}
		s.AlreadyAvailableUSD = s.ExpectedUSD.Sub(fee).Sub(s.ReleaseUSD).Add(s.RecalledReleasedUSD)
		return s, err
	})
	if err != nil || len(list) == 0 {
		return list, total, err
	}
	ids := make([]uuid.UUID, len(list))
	index := make(map[uuid.UUID]*Settlement, len(list))
	for i := range list {
		ids[i], index[list[i].ID] = list[i].ID, &list[i]
	}
	rows, err := r.q(ctx).Query(ctx, `SELECT settlement_id, id, amount_usd, reference, note, paid_at, created_at, deposit_id
		FROM broker_settlement_payments WHERE settlement_id = ANY($1) ORDER BY paid_at, created_at, id`, ids)
	if err != nil {
		return nil, 0, err
	}
	if err := scanEach(rows, func(row pgx.Rows) error {
		var id uuid.UUID
		var p SettlementPayment
		if err := row.Scan(&id, &p.ID, &p.AmountUSD, &p.Reference, &p.Note, &p.PaidAt, &p.CreatedAt, &p.DepositID); err != nil {
			return err
		}
		s := index[id]
		s.Payments, s.PaidUSD = append(s.Payments, p), s.PaidUSD.Add(p.AmountUSD)
		return nil
	}); err != nil {
		return nil, 0, err
	}
	for i := range list {
		list[i].OutstandingUSD = decimal.Max(list[i].ExpectedUSD.Sub(list[i].CarriedUSD).Sub(list[i].PaidUSD), decimal.Zero).RoundCeil(2)
	}
	return list, total, nil
}

// Receivable is what one broker still has to pay: trades in no settlement yet, plus its open settlements.
type Receivable struct {
	TenantID                 uuid.UUID       `json:"tenant_id"`
	TenantCode               string          `json:"tenant_code"`
	UnsettledUSD             decimal.Decimal `json:"unsettled_usd"`
	OldestUnsettledCloseTime *time.Time      `json:"oldest_unsettled_close_time"`
	OpenExpectedUSD          decimal.Decimal `json:"open_expected_usd"`
	OpenPaidUSD              decimal.Decimal `json:"open_paid_usd"`
	// OutstandingUSD never nets an overpaid settlement against another one.
	OutstandingUSD decimal.Decimal `json:"outstanding_usd"`
	HeldUSD        decimal.Decimal `json:"held_usd"`
	// CreditUSD is what the broker overpaid on released settlements and no later settlement has used.
	CreditUSD decimal.Decimal `json:"credit_usd"`
}

// openSettlements is one row per OPEN settlement with its live expected amount and what covers it: payments and carried credit.
const openSettlements = `
SELECT s.tenant_id, s.id, s.cutoff, s.carried_usd AS carried,
       (SELECT COALESCE(SUM(x.rebate_usd), 0) FROM transactions x WHERE x.settlement_id = s.id) AS expected,
       (SELECT COALESCE(SUM(p.amount_usd), 0) FROM broker_settlement_payments p WHERE p.settlement_id = s.id) AS paid
FROM broker_settlements s WHERE s.status = 'OPEN'`

// outstandingOf rounds up to a cent, the smallest payment wallet-svc accepts, for one openSettlements row o.
const outstandingOf = `CEIL(GREATEST(o.expected - o.carried - o.paid, 0) * 100) / 100`

// ListReceivables returns one row per tenant in scope (nil = all).
func (r *Repository) ListReceivables(ctx context.Context, scope []uuid.UUID) ([]Receivable, error) {
	credit, err := r.credits(ctx, scope)
	if err != nil {
		return nil, err
	}
	return collect(ctx, r, `
		SELECT t.id, t.code, un.amount, un.oldest, op.expected, op.paid, op.outstanding,
		       (SELECT COALESCE(SUM(wa.held_balance), 0) FROM wallet_accounts wa WHERE wa.tenant_id = t.id)
		FROM tenants t
		CROSS JOIN LATERAL (
		  SELECT COALESCE(SUM(x.rebate_usd), 0) AS amount, MIN(x.close_time) AS oldest
		  FROM transactions x WHERE x.tenant_id = t.id AND x.settlement_id IS NULL AND x.status = 'PROCESSED') un
		CROSS JOIN LATERAL (
		  SELECT COALESCE(SUM(o.expected), 0) AS expected, COALESCE(SUM(o.paid), 0) AS paid,
		         COALESCE(SUM(`+outstandingOf+`), 0) AS outstanding
		  FROM (`+openSettlements+` AND s.tenant_id = t.id) o) op
		WHERE `+inScope("t.id", 1)+` ORDER BY t.code`, []any{scope}, func(row pgx.CollectableRow) (Receivable, error) {
		var v Receivable
		err := row.Scan(&v.TenantID, &v.TenantCode, &v.UnsettledUSD, &v.OldestUnsettledCloseTime, &v.OpenExpectedUSD,
			&v.OpenPaidUSD, &v.OutstandingUSD, &v.HeldUSD)
		v.CreditUSD = credit[v.TenantID]
		return v, err
	})
}

// releasedSums remembers the expected amount of released settlements. It is final, because a later clawback goes to
// the next settlement, so the whole trade history is summed once per server instead of on every request.
type releasedSums struct {
	mu   sync.Mutex
	sums map[uuid.UUID]decimal.Decimal
}

// credits returns each tenant's free credit: SUM(paid + carried - expected) over released settlements, less every carried amount.
func (r *Repository) credits(ctx context.Context, scope []uuid.UUID) (map[uuid.UUID]decimal.Decimal, error) {
	out := map[uuid.UUID]decimal.Decimal{}
	released := map[uuid.UUID]uuid.UUID{} // settlement to tenant
	rows, err := r.q(ctx).Query(ctx, `
		SELECT s.tenant_id, s.id, s.status = 'RELEASED', s.carried_usd,
		       (SELECT COALESCE(SUM(p.amount_usd), 0) FROM broker_settlement_payments p WHERE p.settlement_id = s.id)
		FROM broker_settlements s WHERE `+inScope("s.tenant_id", 1), scope)
	if err != nil {
		return nil, err
	}
	if err := scanEach(rows, func(row pgx.Rows) error {
		var tenant, id uuid.UUID
		var done bool
		var carried, paid decimal.Decimal
		if err := row.Scan(&tenant, &id, &done, &carried, &paid); err != nil {
			return err
		}
		if done {
			// Its own carried amount was both received and used, so only the payments remain
			released[id], out[tenant] = tenant, out[tenant].Add(paid)
		} else {
			out[tenant] = out[tenant].Sub(carried)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	r.released.mu.Lock()
	defer r.released.mu.Unlock()
	if err := r.sumReleased(ctx, released); err != nil {
		return nil, err
	}
	for id, tenant := range released {
		out[tenant] = out[tenant].Sub(r.released.sums[id])
	}
	return out, nil
}

// sumReleased adds the settlements that r.released does not know yet; the caller holds its lock.
func (r *Repository) sumReleased(ctx context.Context, released map[uuid.UUID]uuid.UUID) error {
	var unknown []uuid.UUID
	for id := range released {
		if _, ok := r.released.sums[id]; !ok {
			unknown = append(unknown, id)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	rows, err := r.q(ctx).Query(ctx, `SELECT s.id, COALESCE(SUM(x.rebate_usd), 0)
		FROM unnest($1::uuid[]) AS s(id) LEFT JOIN transactions x ON x.settlement_id = s.id GROUP BY 1`, unknown)
	if err != nil {
		return err
	}
	return scanEach(rows, func(row pgx.Rows) error {
		var id uuid.UUID
		var sum decimal.Decimal
		if err := row.Scan(&id, &sum); err != nil {
			return err
		}
		r.released.sums[id] = sum
		return nil
	})
}

// Solvency compares the vault with what members may withdraw.
type Solvency struct {
	// VaultUSDT is nil when the chain could not be read.
	VaultUSDT *decimal.Decimal `json:"vault_usdt"`
	// AvailableUSD counts positive balances only: a member in debt does not lower what the others are owed.
	AvailableUSD              decimal.Decimal `json:"available_usd"`
	PendingUSD                decimal.Decimal `json:"pending_usd"`
	HeldUSD                   decimal.Decimal `json:"held_usd"`
	PayableUSD                decimal.Decimal `json:"payable_usd"`
	OutstandingFromBrokersUSD decimal.Decimal `json:"outstanding_from_brokers_usd"`
	// Covered is false when the vault is short and when it could not be read.
	Covered bool `json:"covered"`
}

// Solvency reports platform-wide totals; vault is nil when unreadable.
func (r *Repository) Solvency(ctx context.Context, vault *decimal.Decimal) (*Solvency, error) {
	s := &Solvency{VaultUSDT: vault}
	if err := r.q(ctx).QueryRow(ctx, `
		SELECT COALESCE(SUM(available_balance) FILTER (WHERE available_balance > 0), 0), COALESCE(SUM(pending_balance), 0), COALESCE(SUM(held_balance), 0)
		FROM wallet_accounts`).Scan(&s.AvailableUSD, &s.PendingUSD, &s.HeldUSD); err != nil {
		return nil, err
	}
	if err := r.q(ctx).QueryRow(ctx, `SELECT COALESCE(SUM(`+outstandingOf+`), 0) FROM (`+openSettlements+`) o`).
		Scan(&s.OutstandingFromBrokersUSD); err != nil {
		return nil, err
	}
	s.PayableUSD = s.AvailableUSD.Add(s.PendingUSD)
	s.Covered = vault != nil && vault.GreaterThanOrEqual(s.PayableUSD)
	return s, nil
}

// IngestFailure is broker data that was refused; the payload stays on the server.
type IngestFailure struct {
	ID            uuid.UUID `json:"id"`
	TenantID      uuid.UUID `json:"tenant_id"`
	TenantCode    string    `json:"tenant_code"`
	Source        string    `json:"source"`
	Kind          string    `json:"kind"`
	Ref           string    `json:"ref"`
	StatementDate *string   `json:"statement_date"`
	Reason        string    `json:"reason"`
	Status        string    `json:"status"`
	Attempts      int       `json:"attempts"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	ResolvedNote  string    `json:"resolved_note"`
}

// ListIngestFailures returns refused broker data, newest first; empty source and nil date match everything.
func (r *Repository) ListIngestFailures(ctx context.Context, f Filter, source string, date *time.Time) ([]IngestFailure, int64, error) {
	w := &where{}
	w.scope("i.tenant_id", f)
	if f.Status != "" {
		w.add("i.status = %s", f.Status)
	}
	if source != "" {
		w.add("i.source = %s", source)
	}
	if date != nil {
		w.add("i.statement_date = %s::date", *date)
	}
	var total int64
	if err := r.q(ctx).QueryRow(ctx, "SELECT COUNT(*) FROM ingest_failures i "+w.sql(), w.args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	list, err := collect(ctx, r, `
		SELECT i.id, i.tenant_id, t.code, i.source, i.kind, i.ref, i.statement_date::text, i.reason, i.status, i.attempts,
		       i.created_at, i.updated_at, i.resolved_note
		FROM ingest_failures i JOIN tenants t ON t.id = i.tenant_id `+w.sql()+
		" ORDER BY i.created_at DESC, i.id "+w.page(f), w.args, func(row pgx.CollectableRow) (IngestFailure, error) {
		var v IngestFailure
		return v, row.Scan(&v.ID, &v.TenantID, &v.TenantCode, &v.Source, &v.Kind, &v.Ref, &v.StatementDate, &v.Reason, &v.Status,
			&v.Attempts, &v.CreatedAt, &v.UpdatedAt, &v.ResolvedNote)
	})
	return list, total, err
}
