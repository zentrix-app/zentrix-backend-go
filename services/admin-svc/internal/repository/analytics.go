package repository

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/tradesql"
)

// LargeWithdrawalUSDT splits withdrawals into small (<=) and large (>) buckets.
const LargeWithdrawalUSDT = 1000

// FastWithdrawal is the request-to-confirmation time a withdrawal must beat to count as fast.
const FastWithdrawal = 5 * time.Minute

// Tier of a fact row: the member's role, or TierUnowned for an MT account no member claimed.
const TierUnowned = "NONE"

// CommissionFact sums commission rows; Tier is the beneficiary's role in the trade, Agent the F1 it was split through.
type CommissionFact struct {
	Day         string          `json:"d"`
	Tenant      string          `json:"t"`
	Tier        string          `json:"r"`
	Agent       string          `json:"a"`
	Symbol      string          `json:"s"`
	AccountType string          `json:"k"`
	Commission  decimal.Decimal `json:"commission"`
	Clawback    decimal.Decimal `json:"clawback"`
}

// TradeFact sums closed trades; Tier is the trader's role in the trade, Agent the F1 it was split through.
type TradeFact struct {
	Day         string          `json:"d"`
	Tenant      string          `json:"t"`
	Tier        string          `json:"r"`
	Agent       string          `json:"a"`
	Symbol      string          `json:"s"`
	AccountType string          `json:"k"`
	Lots        decimal.Decimal `json:"lots"`
	Trades      int64           `json:"trades"`
}

type MemberFact struct {
	Day    string `json:"d"`
	Tenant string `json:"t"`
	Tier   string `json:"r"`
	Agent  string `json:"a"`
	Count  int64  `json:"n"`
}

// MemberTotal is today's headcount; Linked excludes F2 rows still waiting for a parent.
type MemberTotal struct {
	Tenant string `json:"t"`
	Tier   string `json:"r"`
	Agent  string `json:"a"`
	Count  int64  `json:"n"`
	Linked int64  `json:"linked"`
}

// WithdrawalFact counts non-failed withdrawals by request day.
type WithdrawalFact struct {
	Day       string          `json:"d"`
	Tenant    string          `json:"t"`
	Tier      string          `json:"r"`
	Agent     string          `json:"a"`
	Large     bool            `json:"large"`
	Count     int64           `json:"n"`
	Amount    decimal.Decimal `json:"amount"`
	Confirmed int64           `json:"confirmed"`
	Fast      int64           `json:"fast"`
}

type StatementDay struct {
	Tenant string `json:"t"`
	Date   string `json:"date"`
	Status string `json:"status"`
}

type FactTenant struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

type FactAgent struct {
	ID       string    `json:"id"`
	Tenant   string    `json:"tenant"`
	Name     string    `json:"name"`
	JoinedAt time.Time `json:"joined_at"`
}

// AnalyticsFacts is every measure the overview needs, pre-grouped so the client can filter and sum exactly.
type AnalyticsFacts struct {
	From                time.Time        `json:"from"`
	To                  time.Time        `json:"to"`
	TimeZone            string           `json:"time_zone"`
	LargeWithdrawalUSDT int              `json:"large_withdrawal_usdt"`
	Tenants             []FactTenant     `json:"tenants"`
	Agents              []FactAgent      `json:"agents"`
	Commission          []CommissionFact `json:"commission"`
	Trades              []TradeFact      `json:"trades"`
	NewMembers          []MemberFact     `json:"new_members"`
	MemberTotals        []MemberTotal    `json:"member_totals"`
	Withdrawals         []WithdrawalFact `json:"withdrawals"`
	Statements          []StatementDay   `json:"statements"`
}

const (
	dayOf = `((%s AT TIME ZONE '` + ReportTimeZone + `')::date)::text`
	// tradeBranch finds who split trade x: the tree may have changed since, and a clawback follows the trade it recalls.
	// Each role has at most one slice per trade. An F1 whose slice was zero has no row, so the R1 deal on the F0's names him.
	tradeBranch = `
LEFT JOIN commission_transactions f1c ON f1c.transaction_id = COALESCE(x.original_transaction_id, x.id) AND f1c.role = 'F1'
LEFT JOIN commission_transactions f0c ON f0c.transaction_id = COALESCE(x.original_transaction_id, x.id) AND f0c.role = 'F0'
LEFT JOIN commission_agreements r1 ON r1.id = f0c.r1_agreement_id`
	// branchF1 is the F1 of a tradeBranch row, NULL when the F0 kept everything.
	branchF1 = `COALESCE(f1c.beneficiary_tenant_user_id, r1.child_tenant_user_id)`
	// traderTier is the role trader tr held in trade x; without any slice only the current role is known.
	traderTier = `CASE WHEN tr.id IS NULL THEN '` + TierUnowned + `' WHEN f0c.beneficiary_tenant_user_id = tr.id THEN 'F0'
  WHEN ` + branchF1 + ` = tr.id THEN 'F1' WHEN f0c.id IS NULL AND f1c.id IS NULL THEN tr.role ELSE 'F2' END`
	// agentOf is the F1 heading the member's branch, '' for F0 and for F2 hanging off F0 or no one.
	agentOf = `COALESCE(CASE WHEN %[1]s.role = 'F1' THEN %[1]s.id WHEN %[1]s.role = 'F2' AND %[2]s.role = 'F1' THEN %[2]s.id END::text, '')`
)

var (
	queryCommissionFacts = `
SELECT ` + sprintf(dayOf, "x.close_time") + `, t.code, ct.role, COALESCE(` + branchF1 + `::text, ''), x.symbol, ta.account_type,
       COALESCE(SUM(ct.commission_amount) FILTER (WHERE x.type = 'TRADE'), 0),
       COALESCE(SUM(-ct.commission_amount) FILTER (WHERE x.type = 'CLAWBACK'), 0)
FROM commission_transactions ct
JOIN transactions x ON x.id = ct.transaction_id
JOIN tenants t ON t.id = x.tenant_id
JOIN trading_accounts ta ON ta.id = x.trading_account_id
` + tradeBranch + `
WHERE x.close_time >= $1 AND x.close_time < $2 AND ` + inScope("x.tenant_id", 3) + `
GROUP BY 1, 2, 3, 4, 5, 6`

	queryTradeFacts = `
SELECT ` + sprintf(dayOf, "x.close_time") + `, t.code, ` + traderTier + `, COALESCE(` + branchF1 + `::text, ''),
       x.symbol, ta.account_type, SUM(x.lots), COUNT(*)
FROM transactions x
JOIN tenants t ON t.id = x.tenant_id
JOIN trading_accounts ta ON ta.id = x.trading_account_id
LEFT JOIN tenant_users tr ON tr.id = ` + tradesql.Owner("x", "ta") + tradeBranch + `
WHERE x.type = 'TRADE' AND x.close_time >= $1 AND x.close_time < $2 AND ` + inScope("x.tenant_id", 3) + `
GROUP BY 1, 2, 3, 4, 5, 6`

	queryMemberFacts = `
SELECT ` + sprintf(dayOf, "tu.created_at") + `, t.code, tu.role, ` + sprintf(agentOf, "tu", "tp") + `, COUNT(*)
FROM tenant_users tu
JOIN tenants t ON t.id = tu.tenant_id
LEFT JOIN tenant_users tp ON tp.id = tu.parent_tenant_user_id
WHERE tu.created_at >= $1 AND tu.created_at < $2 AND ` + inScope("tu.tenant_id", 3) + `
GROUP BY 1, 2, 3, 4`

	queryMemberTotals = `
SELECT t.code, tu.role, ` + sprintf(agentOf, "tu", "tp") + `, COUNT(*),
       COUNT(*) FILTER (WHERE NOT (tu.role = 'F2' AND tu.parent_tenant_user_id IS NULL))
FROM tenant_users tu
JOIN tenants t ON t.id = tu.tenant_id
LEFT JOIN tenant_users tp ON tp.id = tu.parent_tenant_user_id
WHERE ` + inScope("tu.tenant_id", 1) + `
GROUP BY 1, 2, 3`

	queryWithdrawalFacts = `
SELECT ` + sprintf(dayOf, "w.requested_at") + `, t.code, tu.role, ` + sprintf(agentOf, "tu", "tp") + `, w.amount > $3,
       COUNT(*), SUM(w.amount), COUNT(*) FILTER (WHERE w.status = 'CONFIRMED'),
       COUNT(*) FILTER (WHERE w.status = 'CONFIRMED' AND w.completed_at - w.requested_at <= $4 * INTERVAL '1 second')
FROM withdrawals w
JOIN tenants t ON t.id = w.tenant_id
JOIN tenant_users tu ON tu.id = w.tenant_user_id
LEFT JOIN tenant_users tp ON tp.id = tu.parent_tenant_user_id
WHERE w.status <> 'FAILED' AND w.requested_at >= $1 AND w.requested_at < $2 AND ` + inScope("w.tenant_id", 5) + `
GROUP BY 1, 2, 3, 4, 5`

	// One row per tenant and day: the latest statement received for it.
	queryStatementDays = `
SELECT DISTINCT ON (s.tenant_id, s.statement_date) t.code, s.statement_date::text, s.status
FROM broker_statements s
JOIN tenants t ON t.id = s.tenant_id
WHERE s.statement_date >= ($1::timestamptz AT TIME ZONE '` + ReportTimeZone + `')::date
  AND s.statement_date < ($2::timestamptz AT TIME ZONE '` + ReportTimeZone + `')::date
  AND ` + inScope("s.tenant_id", 3) + `
ORDER BY s.tenant_id, s.statement_date, s.received_at DESC`

	queryFactAgents = `
SELECT tu.id::text, t.code, ` + memberName("tu") + `, tu.created_at
FROM tenant_users tu JOIN tenants t ON t.id = tu.tenant_id
WHERE tu.role = 'F1' AND ` + inScope("tu.tenant_id", 1) + ` ORDER BY t.code, 3`
)

// AnalyticsFacts loads the grouped facts for [from, to) of the tenants in scope (nil = all).
func (r *Repository) AnalyticsFacts(ctx context.Context, scope []uuid.UUID, from, to time.Time) (*AnalyticsFacts, error) {
	f := &AnalyticsFacts{From: from, To: to, TimeZone: ReportTimeZone, LargeWithdrawalUSDT: LargeWithdrawalUSDT}
	var err error
	window := []any{from, to, scope}
	if f.Tenants, err = collect(ctx, r, `SELECT code, name FROM tenants WHERE `+inScope("id", 1)+` ORDER BY created_at`, []any{scope}, func(row pgx.CollectableRow) (FactTenant, error) {
		var t FactTenant
		return t, row.Scan(&t.Code, &t.Name)
	}); err != nil {
		return nil, err
	}
	if f.Agents, err = collect(ctx, r, queryFactAgents, []any{scope}, func(row pgx.CollectableRow) (FactAgent, error) {
		var a FactAgent
		return a, row.Scan(&a.ID, &a.Tenant, &a.Name, &a.JoinedAt)
	}); err != nil {
		return nil, err
	}
	if f.Commission, err = collect(ctx, r, queryCommissionFacts, window, func(row pgx.CollectableRow) (CommissionFact, error) {
		var c CommissionFact
		return c, row.Scan(&c.Day, &c.Tenant, &c.Tier, &c.Agent, &c.Symbol, &c.AccountType, &c.Commission, &c.Clawback)
	}); err != nil {
		return nil, err
	}
	if f.Trades, err = collect(ctx, r, queryTradeFacts, window, func(row pgx.CollectableRow) (TradeFact, error) {
		var t TradeFact
		return t, row.Scan(&t.Day, &t.Tenant, &t.Tier, &t.Agent, &t.Symbol, &t.AccountType, &t.Lots, &t.Trades)
	}); err != nil {
		return nil, err
	}
	if f.NewMembers, err = collect(ctx, r, queryMemberFacts, window, func(row pgx.CollectableRow) (MemberFact, error) {
		var m MemberFact
		return m, row.Scan(&m.Day, &m.Tenant, &m.Tier, &m.Agent, &m.Count)
	}); err != nil {
		return nil, err
	}
	if f.MemberTotals, err = collect(ctx, r, queryMemberTotals, []any{scope}, func(row pgx.CollectableRow) (MemberTotal, error) {
		var m MemberTotal
		return m, row.Scan(&m.Tenant, &m.Tier, &m.Agent, &m.Count, &m.Linked)
	}); err != nil {
		return nil, err
	}
	wdArgs := []any{from, to, LargeWithdrawalUSDT, int(FastWithdrawal.Seconds()), scope}
	if f.Withdrawals, err = collect(ctx, r, queryWithdrawalFacts, wdArgs, func(row pgx.CollectableRow) (WithdrawalFact, error) {
		var w WithdrawalFact
		return w, row.Scan(&w.Day, &w.Tenant, &w.Tier, &w.Agent, &w.Large, &w.Count, &w.Amount, &w.Confirmed, &w.Fast)
	}); err != nil {
		return nil, err
	}
	f.Statements, err = collect(ctx, r, queryStatementDays, window, func(row pgx.CollectableRow) (StatementDay, error) {
		var s StatementDay
		return s, row.Scan(&s.Tenant, &s.Date, &s.Status)
	})
	return f, err
}

// collect runs one query and maps every row; it never returns a nil slice.
func collect[T any](ctx context.Context, r *Repository, sql string, args []any, fn pgx.RowToFunc[T]) ([]T, error) {
	rows, err := r.q(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, fn)
	if out == nil {
		out = []T{}
	}
	return out, err
}

func scanEach(rows pgx.Rows, fn func(pgx.Rows) error) error {
	defer rows.Close()
	for rows.Next() {
		if err := fn(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}
