package repository

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

const (
	StatementProcessed = "PROCESSED"
	StatementFailed    = "FAILED"

	// maxReconLines caps each difference list of one tenant; the counts stay complete.
	maxReconLines = 100
)

// ReconSums totals one side of the report; clawbacks are positive amounts.
type ReconSums struct {
	Trades      int64           `json:"trades"`
	Clawbacks   int64           `json:"clawbacks"`
	RebateUSD   decimal.Decimal `json:"rebate_usd"`
	ClawbackUSD decimal.Decimal `json:"clawback_usd"`
}

type ReconLine struct {
	Kind      string          `json:"kind"`
	Ref       string          `json:"ref"`
	AmountUSD decimal.Decimal `json:"amount_usd"`
}

type ReconMismatch struct {
	Kind         string          `json:"kind"`
	Ref          string          `json:"ref"`
	StatementUSD decimal.Decimal `json:"statement_usd"`
	RecordedUSD  decimal.Decimal `json:"recorded_usd"`
}

type ReconCounts struct {
	Missing        int64 `json:"missing"`
	Mismatched     int64 `json:"mismatched"`
	NotInStatement int64 `json:"not_in_statement"`
}

// Reconciliation compares one broker statement day with the recorded transactions.
type Reconciliation struct {
	TenantID        uuid.UUID `json:"tenant_id"`
	TenantCode      string    `json:"tenant_code"`
	Date            string    `json:"date"`
	StatementStatus *string   `json:"statement_status"`
	Statement       ReconSums `json:"statement"`
	// Recorded covers the statement's lines wherever they closed, plus what NotInStatement counts.
	Recorded       ReconSums       `json:"recorded"`
	Missing        []ReconLine     `json:"missing"`
	Mismatched     []ReconMismatch `json:"mismatched"`
	NotInStatement []ReconLine     `json:"not_in_statement"`
	Counts         ReconCounts     `json:"counts"`
	OK             bool            `json:"ok"`

	linesAccepted int64
}

// differences counts what a processed statement and the recorded trades do not agree on; zero when there is nothing to compare.
func (v *Reconciliation) differences() ReconCounts {
	if v.StatementStatus == nil || *v.StatementStatus == StatementFailed {
		return ReconCounts{}
	}
	c := v.Counts
	if v.linesAccepted > 0 && v.Statement.Trades+v.Statement.Clawbacks == 0 {
		// Accepted lines without a stored copy: the statement predates broker_statement_lines, nothing can be compared.
		c.NotInStatement = 0
	}
	return c
}

// The queries below take the days in $1.
const (
	// dayClawbacks reads each day's arrivals once for all tenants, because no index covers a tenant's clawbacks by arrival.
	dayClawbacks = `
WITH day_clawbacks AS MATERIALIZED (
  SELECT d.day, x.tenant_id, x.external_transaction_id, x.rebate_usd
  FROM unnest($1::date[]) AS d(day)
  JOIN transactions x ON x.received_at >= d.day::timestamp AT TIME ZONE 'UTC' AND x.received_at < (d.day + 1)::timestamp AT TIME ZONE 'UTC'
  WHERE x.type = 'CLAWBACK' AND x.status = 'PROCESSED')`

	// statementPairs matches the lines of tenant t on day d.day with what the commission engine recorded. A PENDING trade is
	// recorded too: it only waits for its trader's place in the tree.
	statementPairs = `broker_statement_lines l
  LEFT JOIN transactions x ON x.tenant_id = l.tenant_id AND x.external_transaction_id = l.ref AND x.type = l.kind AND x.status IN ('PROCESSED', 'PENDING')
  WHERE l.tenant_id = t.id AND l.statement_date = d.day`

	// unlistedRows are transactions of tenant t that no statement of any day lists. A trade belongs to the UTC day it closed;
	// a clawback keeps its trade's close_time, so it belongs to the UTC day it arrived.
	unlistedRows = `(
  SELECT x.type AS kind, x.external_transaction_id AS ref, ABS(x.rebate_usd) AS amount FROM transactions x
  WHERE x.tenant_id = t.id AND x.type = 'TRADE' AND x.status IN ('PROCESSED', 'PENDING')
    AND x.close_time >= d.day::timestamp AT TIME ZONE 'UTC' AND x.close_time < (d.day + 1)::timestamp AT TIME ZONE 'UTC'
    AND NOT EXISTS (SELECT 1 FROM broker_statement_lines l WHERE l.tenant_id = x.tenant_id AND l.kind = 'TRADE' AND l.ref = x.external_transaction_id)
  UNION ALL
  SELECT 'CLAWBACK', x.external_transaction_id, ABS(x.rebate_usd) FROM day_clawbacks x
  WHERE x.tenant_id = t.id AND x.day = d.day
    AND NOT EXISTS (SELECT 1 FROM broker_statement_lines l WHERE l.tenant_id = x.tenant_id AND l.kind = 'CLAWBACK' AND l.ref = x.external_transaction_id))`

	queryReconDays = dayClawbacks + `
SELECT t.id, t.code, d.day::text, st.status, COALESCE(st.lines_accepted, 0),
       l.trades, l.clawbacks, l.rebate, l.clawback,
       l.rec_trades + u.trades, l.rec_clawbacks + u.clawbacks, l.rec_rebate + u.rebate, l.rec_clawback + u.clawback,
       l.missing, l.mismatched, u.trades + u.clawbacks
FROM tenants t
CROSS JOIN unnest($1::date[]) AS d(day)
LEFT JOIN LATERAL (
  SELECT status, lines_accepted FROM broker_statements bs WHERE bs.tenant_id = t.id AND bs.statement_date = d.day
  ORDER BY received_at DESC, id DESC LIMIT 1) st ON TRUE
CROSS JOIN LATERAL (
  SELECT COUNT(*) FILTER (WHERE l.kind = 'TRADE') AS trades, COUNT(*) FILTER (WHERE l.kind = 'CLAWBACK') AS clawbacks,
         COALESCE(SUM(l.amount_usd) FILTER (WHERE l.kind = 'TRADE'), 0) AS rebate,
         COALESCE(SUM(l.amount_usd) FILTER (WHERE l.kind = 'CLAWBACK'), 0) AS clawback,
         COUNT(x.id) FILTER (WHERE l.kind = 'TRADE') AS rec_trades, COUNT(x.id) FILTER (WHERE l.kind = 'CLAWBACK') AS rec_clawbacks,
         COALESCE(SUM(x.rebate_usd) FILTER (WHERE l.kind = 'TRADE'), 0) AS rec_rebate,
         COALESCE(SUM(-x.rebate_usd) FILTER (WHERE l.kind = 'CLAWBACK'), 0) AS rec_clawback,
         COUNT(*) FILTER (WHERE x.id IS NULL AND ($3::timestamptz IS NULL OR l.updated_at < $3)) AS missing,
         COUNT(*) FILTER (WHERE ABS(x.rebate_usd) <> l.amount_usd) AS mismatched
  FROM ` + statementPairs + `) l
CROSS JOIN LATERAL (
  SELECT COUNT(*) FILTER (WHERE kind = 'TRADE') AS trades, COUNT(*) FILTER (WHERE kind = 'CLAWBACK') AS clawbacks,
         COALESCE(SUM(amount) FILTER (WHERE kind = 'TRADE'), 0) AS rebate, COALESCE(SUM(amount) FILTER (WHERE kind = 'CLAWBACK'), 0) AS clawback
  FROM ` + unlistedRows + ` n) u
WHERE ($2::uuid[] IS NULL OR t.id = ANY($2::uuid[]))
ORDER BY t.code, d.day DESC`

	// Difference lists for the tenants in $2 on the days in $1, biggest amounts first, $3 rows each.
	queryReconMissing = `
SELECT t.id, v.* FROM unnest($2::uuid[]) AS t(id) CROSS JOIN unnest($1::date[]) AS d(day)
CROSS JOIN LATERAL (SELECT l.kind, l.ref, l.amount_usd FROM ` + statementPairs + ` AND x.id IS NULL
  ORDER BY l.amount_usd DESC, l.ref LIMIT $3) v`
	queryReconMismatched = `
SELECT t.id, v.* FROM unnest($2::uuid[]) AS t(id) CROSS JOIN unnest($1::date[]) AS d(day)
CROSS JOIN LATERAL (SELECT l.kind, l.ref, l.amount_usd, ABS(x.rebate_usd) FROM ` + statementPairs + ` AND ABS(x.rebate_usd) <> l.amount_usd
  ORDER BY ABS(ABS(x.rebate_usd) - l.amount_usd) DESC, l.ref LIMIT $3) v`
	queryReconUnlisted = dayClawbacks + `
SELECT t.id, v.* FROM unnest($2::uuid[]) AS t(id) CROSS JOIN unnest($1::date[]) AS d(day)
CROSS JOIN LATERAL (SELECT n.kind, n.ref, n.amount FROM ` + unlistedRows + ` n ORDER BY n.amount DESC, n.ref LIMIT $3) v`
)

// reconDays returns the totals and counts of each tenant and day. Lines stored at or after pendingSince are not yet
// counted as missing, since the commission engine may still be working through them; nil counts every line.
func (r *Repository) reconDays(ctx context.Context, scope []uuid.UUID, days []string, pendingSince *time.Time) ([]Reconciliation, error) {
	return collect(ctx, r, queryReconDays, []any{days, scope, pendingSince}, func(row pgx.CollectableRow) (Reconciliation, error) {
		v := Reconciliation{Missing: []ReconLine{}, Mismatched: []ReconMismatch{}, NotInStatement: []ReconLine{}}
		err := row.Scan(&v.TenantID, &v.TenantCode, &v.Date, &v.StatementStatus, &v.linesAccepted,
			&v.Statement.Trades, &v.Statement.Clawbacks, &v.Statement.RebateUSD, &v.Statement.ClawbackUSD,
			&v.Recorded.Trades, &v.Recorded.Clawbacks, &v.Recorded.RebateUSD, &v.Recorded.ClawbackUSD,
			&v.Counts.Missing, &v.Counts.Mismatched, &v.Counts.NotInStatement)
		v.OK = v.StatementStatus != nil && *v.StatementStatus == StatementProcessed && v.Counts == ReconCounts{}
		return v, err
	})
}

// Reconcile compares the statement of one UTC day with the recorded transactions, one row per tenant in scope (nil = all).
func (r *Repository) Reconcile(ctx context.Context, scope []uuid.UUID, day time.Time) ([]Reconciliation, error) {
	days := []string{day.Format(time.DateOnly)}
	list, err := r.reconDays(ctx, scope, days, nil)
	if err != nil {
		return nil, err
	}
	index := map[uuid.UUID]*Reconciliation{}
	var missing, mismatched, unlisted []uuid.UUID
	for i := range list {
		v := &list[i]
		index[v.TenantID] = v
		if v.Counts.Missing > 0 {
			missing = append(missing, v.TenantID)
		}
		if v.Counts.Mismatched > 0 {
			mismatched = append(mismatched, v.TenantID)
		}
		if v.Counts.NotInStatement > 0 {
			unlisted = append(unlisted, v.TenantID)
		}
	}
	load := func(sql string, ids []uuid.UUID, add func(row pgx.Rows) error) error {
		if len(ids) == 0 {
			return nil
		}
		rows, err := r.q(ctx).Query(ctx, sql, days, ids, maxReconLines)
		if err != nil {
			return err
		}
		return scanEach(rows, add)
	}
	line := func(list func(*Reconciliation) *[]ReconLine) func(pgx.Rows) error {
		return func(row pgx.Rows) error {
			var id uuid.UUID
			var l ReconLine
			if err := row.Scan(&id, &l.Kind, &l.Ref, &l.AmountUSD); err != nil {
				return err
			}
			dst := list(index[id])
			*dst = append(*dst, l)
			return nil
		}
	}
	if err := load(queryReconMissing, missing, line(func(v *Reconciliation) *[]ReconLine { return &v.Missing })); err != nil {
		return nil, err
	}
	if err := load(queryReconUnlisted, unlisted, line(func(v *Reconciliation) *[]ReconLine { return &v.NotInStatement })); err != nil {
		return nil, err
	}
	err = load(queryReconMismatched, mismatched, func(row pgx.Rows) error {
		var id uuid.UUID
		var m ReconMismatch
		if err := row.Scan(&id, &m.Kind, &m.Ref, &m.StatementUSD, &m.RecordedUSD); err != nil {
			return err
		}
		index[id].Mismatched = append(index[id].Mismatched, m)
		return nil
	})
	return list, err
}
