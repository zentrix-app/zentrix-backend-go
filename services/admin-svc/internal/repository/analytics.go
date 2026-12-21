package repository

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// breakdownLimit caps each ranked breakdown list.
const breakdownLimit = 10

type AnalyticsTotals struct {
	Trades           int64           `json:"trades"`
	Lots             decimal.Decimal `json:"lots"`
	RebateUSD        decimal.Decimal `json:"rebate_usd"`
	ClawbackUSD      decimal.Decimal `json:"clawback_usd"`
	CommissionUSD    decimal.Decimal `json:"commission_usd"`
	ActiveAccounts   int64           `json:"active_accounts"`
	NewMembers       int64           `json:"new_members"`
	WithdrawalsCount int64           `json:"withdrawals_count"`
	WithdrawalsUSD   decimal.Decimal `json:"withdrawals_usd"`
}

// DailyPoint is one calendar day in ReportTimeZone.
type DailyPoint struct {
	Date           string          `json:"date"`
	Trades         int64           `json:"trades"`
	Lots           decimal.Decimal `json:"lots"`
	RebateUSD      decimal.Decimal `json:"rebate_usd"`
	ClawbackUSD    decimal.Decimal `json:"clawback_usd"`
	NewMembers     int64           `json:"new_members"`
	WithdrawalsUSD decimal.Decimal `json:"withdrawals_usd"`
}

// Breakdown is one ranked slice (tenant, symbol or account) of trade data.
type Breakdown struct {
	Key         string          `json:"key"`
	Label       string          `json:"label"`
	Trades      int64           `json:"trades"`
	Lots        decimal.Decimal `json:"lots"`
	RebateUSD   decimal.Decimal `json:"rebate_usd"`
	ClawbackUSD decimal.Decimal `json:"clawback_usd"`
}

type Analytics struct {
	From      time.Time       `json:"from"`
	To        time.Time       `json:"to"`
	Totals    AnalyticsTotals `json:"totals"`
	Daily     []DailyPoint    `json:"daily"`
	ByTenant  []Breakdown     `json:"by_tenant"`
	BySymbol  []Breakdown     `json:"by_symbol"`
	ByAccount []Breakdown     `json:"by_account"`
}

const tradeSums = `COUNT(*) FILTER (WHERE x.type = 'TRADE'),
       COALESCE(SUM(x.lots) FILTER (WHERE x.type = 'TRADE'), 0),
       COALESCE(SUM(x.rebate_usd) FILTER (WHERE x.type = 'TRADE'), 0),
       COALESCE(SUM(-x.rebate_usd) FILTER (WHERE x.type = 'CLAWBACK'), 0)`

const dayExpr = `((%s AT TIME ZONE '` + ReportTimeZone + `')::date)::text`

// Analytics aggregates broker trades, members and withdrawals between from and to.
func (r *Repository) Analytics(ctx context.Context, tenantID *uuid.UUID, from, to time.Time) (*Analytics, error) {
	a := &Analytics{From: from, To: to}
	f := Filter{TenantID: tenantID, From: &from, To: &to}
	days := map[string]*DailyPoint{}
	day := func(d string) *DailyPoint {
		if days[d] == nil {
			days[d] = &DailyPoint{Date: d}
		}
		return days[d]
	}

	w := tradeWhere(f)
	if err := r.db.QueryRow(ctx, "SELECT "+tradeSums+", COUNT(DISTINCT x.trading_account_id) FROM transactions x "+w.sql(), w.args...).
		Scan(&a.Totals.Trades, &a.Totals.Lots, &a.Totals.RebateUSD, &a.Totals.ClawbackUSD, &a.Totals.ActiveAccounts); err != nil {
		return nil, err
	}
	rows, err := r.db.Query(ctx, "SELECT "+sprintf(dayExpr, "x.close_time")+", "+tradeSums+" FROM transactions x "+w.sql()+" GROUP BY 1", w.args...)
	if err != nil {
		return nil, err
	}
	if err := scanEach(rows, func(row pgx.Rows) error {
		var d string
		var p DailyPoint
		if err := row.Scan(&d, &p.Trades, &p.Lots, &p.RebateUSD, &p.ClawbackUSD); err != nil {
			return err
		}
		dp := day(d)
		dp.Trades, dp.Lots, dp.RebateUSD, dp.ClawbackUSD = p.Trades, p.Lots, p.RebateUSD, p.ClawbackUSD
		return nil
	}); err != nil {
		return nil, err
	}

	if err := r.dailyCounts(ctx, f, "tenant_users", "created_at", "COUNT(*), 0", func(d string, n int64, _ decimal.Decimal) {
		day(d).NewMembers = n
		a.Totals.NewMembers += n
	}); err != nil {
		return nil, err
	}
	if err := r.dailyCounts(ctx, f, "withdrawals", "requested_at", "COUNT(*), COALESCE(SUM(amount), 0)", func(d string, n int64, amt decimal.Decimal) {
		day(d).WithdrawalsUSD = amt
		a.Totals.WithdrawalsCount += n
		a.Totals.WithdrawalsUSD = a.Totals.WithdrawalsUSD.Add(amt)
	}); err != nil {
		return nil, err
	}

	cw := &where{}
	if tenantID != nil {
		cw.add("tenant_id = %s", *tenantID)
	}
	cw.add("created_at >= %s", from)
	cw.add("created_at < %s", to)
	if err := r.db.QueryRow(ctx, "SELECT COALESCE(SUM(commission_amount), 0) FROM commission_transactions "+cw.sql(), cw.args...).
		Scan(&a.Totals.CommissionUSD); err != nil {
		return nil, err
	}

	a.Daily = fillDays(days, from, to)
	if a.ByTenant, err = r.breakdown(ctx, f, "t.code", "MAX(t.name)", "JOIN tenants t ON t.id = x.tenant_id"); err != nil {
		return nil, err
	}
	if a.BySymbol, err = r.breakdown(ctx, f, "x.symbol", "x.symbol", ""); err != nil {
		return nil, err
	}
	a.ByAccount, err = r.breakdown(ctx, f, "ta.account_number", "MAX(COALESCE(u.name, '') || ' · ' || t.code)",
		`JOIN trading_accounts ta ON ta.id = x.trading_account_id JOIN tenants t ON t.id = x.tenant_id
		 LEFT JOIN tenant_users tu ON tu.id = x.tenant_user_id LEFT JOIN users u ON u.id = tu.user_id`)
	return a, err
}

func (r *Repository) dailyCounts(ctx context.Context, f Filter, table, col, sums string, put func(string, int64, decimal.Decimal)) error {
	w := &where{}
	if f.TenantID != nil {
		w.add("tenant_id = %s", *f.TenantID)
	}
	w.add(col+" >= %s", *f.From)
	w.add(col+" < %s", *f.To)
	rows, err := r.db.Query(ctx, "SELECT "+sprintf(dayExpr, col)+", "+sums+" FROM "+table+" "+w.sql()+" GROUP BY 1", w.args...)
	if err != nil {
		return err
	}
	return scanEach(rows, func(row pgx.Rows) error {
		var d string
		var n int64
		var amt decimal.Decimal
		if err := row.Scan(&d, &n, &amt); err != nil {
			return err
		}
		put(d, n, amt)
		return nil
	})
}

// breakdown ranks trade data by key; joins must make every column in key and label resolvable.
func (r *Repository) breakdown(ctx context.Context, f Filter, key, label, joins string) ([]Breakdown, error) {
	w := tradeWhere(Filter{TenantID: f.TenantID, From: f.From, To: f.To})
	sql := "SELECT " + key + ", " + label + ", " + tradeSums + " FROM transactions x " + joins + " " + w.sql() +
		" GROUP BY " + key + " ORDER BY 5 DESC, 1 LIMIT " + sprintf("%d", breakdownLimit)
	rows, err := r.db.Query(ctx, sql, w.args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Breakdown, error) {
		var b Breakdown
		err := row.Scan(&b.Key, &b.Label, &b.Trades, &b.Lots, &b.RebateUSD, &b.ClawbackUSD)
		return b, err
	})
}

// fillDays returns one point per calendar day in [from, to), zero where nothing happened.
func fillDays(days map[string]*DailyPoint, from, to time.Time) []DailyPoint {
	loc, err := time.LoadLocation(ReportTimeZone)
	if err != nil {
		loc = time.UTC
	}
	start := from.In(loc)
	cur := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, loc)
	out := []DailyPoint{}
	for ; cur.Before(to); cur = cur.AddDate(0, 0, 1) {
		d := cur.Format(time.DateOnly)
		if p := days[d]; p != nil {
			out = append(out, *p)
			continue
		}
		out = append(out, DailyPoint{Date: d})
	}
	return out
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
