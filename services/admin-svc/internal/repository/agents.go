package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// Agent is an F1 ranked by the trades split through them in a window; Traders is their downline now.
type Agent struct {
	TenantUserID      uuid.UUID       `json:"tenant_user_id"`
	TenantID          uuid.UUID       `json:"tenant_id"`
	TenantCode        string          `json:"tenant_code"`
	Name              string          `json:"name"`
	Email             string          `json:"email"`
	ReferralCode      *string         `json:"referral_code"`
	JoinedAt          time.Time       `json:"joined_at"`
	Traders           int64           `json:"traders"`
	ActiveTraders     int64           `json:"active_traders"`
	Trades            int64           `json:"trades"`
	Lots              decimal.Decimal `json:"lots"`
	RebateUSD         decimal.Decimal `json:"rebate_usd"`
	ClawbackUSD       decimal.Decimal `json:"clawback_usd"`
	CommissionUSD     decimal.Decimal `json:"commission_usd"`
	PrevCommissionUSD decimal.Decimal `json:"prev_commission_usd"`
	// R1 is the F0-to-F1 rate in force now; R2 the F1's default rate for its F2. Nil when unset.
	R1 *decimal.Decimal `json:"r1"`
	R2 *decimal.Decimal `json:"r2"`
	// Trend is the F1's own commission per day over the window, oldest first.
	Trend      []decimal.Decimal `json:"trend"`
	TopTraders []AgentTrader     `json:"top_traders"`
}

// AgentTrader is a member of the branch and the commission the F1 earned from their trades.
type AgentTrader struct {
	TenantUserID  uuid.UUID       `json:"tenant_user_id"`
	Name          string          `json:"name"`
	CommissionUSD decimal.Decimal `json:"commission_usd"`
}

// agentTopTraders caps each F1's trader list.
const agentTopTraders = 3

// tradeSums totals TRADE count, lots, rebate and the clawed-back amount (positive) of x.
const tradeSums = `COUNT(*) FILTER (WHERE x.type = 'TRADE'),
       COALESCE(SUM(x.lots) FILTER (WHERE x.type = 'TRADE'), 0),
       COALESCE(SUM(x.rebate_usd) FILTER (WHERE x.type = 'TRADE'), 0),
       COALESCE(SUM(-x.rebate_usd) FILTER (WHERE x.type = 'CLAWBACK'), 0)`

var queryAgents = `
WITH branch_trades AS MATERIALIZED (
  SELECT ` + branchF1 + ` AS f1_id, x.type, x.tenant_user_id, x.lots, x.rebate_usd
  FROM transactions x` + tradeBranch + `
  WHERE x.close_time >= $1 AND x.close_time < $2 AND ` + inScope("x.tenant_id", 4) + `)
SELECT f1.id, f1.tenant_id, t.code, ` + memberName("f1") + `, ` + memberEmail("f1", "u") + `, f1.referral_code, f1.created_at,
       (SELECT COUNT(*) FROM tenant_users c WHERE c.parent_tenant_user_id = f1.id),
       COUNT(DISTINCT x.tenant_user_id) FILTER (WHERE x.type = 'TRADE' AND x.tenant_user_id <> f1.id),
       ` + tradeSums + `,
       (SELECT COALESCE(SUM(ct.commission_amount), 0) FROM commission_transactions ct
         JOIN transactions cx ON cx.id = ct.transaction_id
         WHERE ct.beneficiary_tenant_user_id = f1.id AND ct.role = 'F1' AND cx.close_time >= $1 AND cx.close_time < $2),
       (SELECT COALESCE(SUM(ct.commission_amount), 0) FROM commission_transactions ct
         JOIN transactions cx ON cx.id = ct.transaction_id
         WHERE ct.beneficiary_tenant_user_id = f1.id AND ct.role = 'F1' AND cx.close_time >= $3 AND cx.close_time < $1),
       (SELECT ca.rate FROM commission_agreements ca
         WHERE ca.child_tenant_user_id = f1.id AND ca.parent_tenant_user_id = f1.parent_tenant_user_id
           AND ca.effective_from <= now() AND (ca.effective_to IS NULL OR ca.effective_to > now())
         ORDER BY ca.effective_from DESC LIMIT 1),
       (SELECT ca.rate FROM commission_agreements ca
         WHERE ca.parent_tenant_user_id = f1.id AND ca.child_tenant_user_id IS NULL
           AND ca.effective_from <= now() AND (ca.effective_to IS NULL OR ca.effective_to > now())
         ORDER BY ca.effective_from DESC LIMIT 1)
FROM tenant_users f1
JOIN tenants t ON t.id = f1.tenant_id
JOIN users u ON u.id = f1.user_id
LEFT JOIN branch_trades x ON x.f1_id = f1.id
WHERE f1.role = 'F1' AND ` + inScope("f1.tenant_id", 4) + `
GROUP BY f1.id, t.code, u.email
ORDER BY 14 DESC, 11 DESC, 4`

// Commission each F1 earned per day of trade close in [from, to).
var queryAgentTrend = `
SELECT ct.beneficiary_tenant_user_id, ((x.close_time AT TIME ZONE '` + ReportTimeZone + `')::date)::text, SUM(ct.commission_amount)
FROM commission_transactions ct
JOIN tenant_users f1 ON f1.id = ct.beneficiary_tenant_user_id AND f1.role = 'F1'
JOIN transactions x ON x.id = ct.transaction_id
WHERE ct.role = 'F1' AND x.close_time >= $1 AND x.close_time < $2 AND ` + inScope("ct.tenant_id", 3) + `
GROUP BY 1, 2`

// Top traders per F1 by the commission the F1 earned from them in [from, to).
var queryAgentTraders = `
SELECT f1_id, trader_id, name, commission FROM (
  SELECT ct.beneficiary_tenant_user_id AS f1_id, x.tenant_user_id AS trader_id, ` + memberName("tr") + ` AS name, SUM(ct.commission_amount) AS commission,
         ROW_NUMBER() OVER (PARTITION BY ct.beneficiary_tenant_user_id ORDER BY SUM(ct.commission_amount) DESC, ` + memberName("tr") + `) AS rank
  FROM commission_transactions ct
  JOIN tenant_users f1 ON f1.id = ct.beneficiary_tenant_user_id AND f1.role = 'F1'
  JOIN transactions x ON x.id = ct.transaction_id
  JOIN tenant_users tr ON tr.id = x.tenant_user_id
  WHERE ct.role = 'F1' AND x.close_time >= $1 AND x.close_time < $2 AND ` + inScope("ct.tenant_id", 4) + `
  GROUP BY 1, 2, 3) ranked
WHERE rank <= $3
ORDER BY f1_id, rank`

// ListAgents ranks F1 agents by commission earned in [from, to); the previous window of equal length feeds the change.
func (r *Repository) ListAgents(ctx context.Context, scope []uuid.UUID, from, to time.Time) ([]Agent, error) {
	rows, err := r.db.Query(ctx, queryAgents, from, to, from.Add(-to.Sub(from)), scope)
	if err != nil {
		return nil, err
	}
	agents, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Agent, error) {
		a := Agent{TopTraders: []AgentTrader{}}
		err := row.Scan(&a.TenantUserID, &a.TenantID, &a.TenantCode, &a.Name, &a.Email, &a.ReferralCode, &a.JoinedAt,
			&a.Traders, &a.ActiveTraders, &a.Trades, &a.Lots, &a.RebateUSD, &a.ClawbackUSD,
			&a.CommissionUSD, &a.PrevCommissionUSD, &a.R1, &a.R2)
		return a, err
	})
	if err != nil || len(agents) == 0 {
		return agents, err
	}
	index := make(map[uuid.UUID]*Agent, len(agents))
	for i := range agents {
		index[agents[i].TenantUserID] = &agents[i]
	}
	if err := r.agentTrends(ctx, index, scope, from, to); err != nil {
		return nil, err
	}
	rows, err = r.db.Query(ctx, queryAgentTraders, from, to, agentTopTraders, scope)
	if err != nil {
		return nil, err
	}
	err = scanEach(rows, func(row pgx.Rows) error {
		var f1 uuid.UUID
		var t AgentTrader
		if err := row.Scan(&f1, &t.TenantUserID, &t.Name, &t.CommissionUSD); err != nil {
			return err
		}
		if a := index[f1]; a != nil {
			a.TopTraders = append(a.TopTraders, t)
		}
		return nil
	})
	return agents, err
}

// agentTrends fills one point per calendar day of [from, to) for every agent.
func (r *Repository) agentTrends(ctx context.Context, index map[uuid.UUID]*Agent, scope []uuid.UUID, from, to time.Time) error {
	days := calendarDays(from, to)
	pos := make(map[string]int, len(days))
	for i, d := range days {
		pos[d] = i
	}
	for _, a := range index {
		a.Trend = make([]decimal.Decimal, len(days))
	}
	rows, err := r.db.Query(ctx, queryAgentTrend, from, to, scope)
	if err != nil {
		return err
	}
	return scanEach(rows, func(row pgx.Rows) error {
		var f1 uuid.UUID
		var day string
		var amount decimal.Decimal
		if err := row.Scan(&f1, &day, &amount); err != nil {
			return err
		}
		if i, ok := pos[day]; ok && index[f1] != nil {
			index[f1].Trend[i] = amount
		}
		return nil
	})
}

// calendarDays lists the ReportTimeZone dates from from's day up to before to.
func calendarDays(from, to time.Time) []string {
	loc, err := time.LoadLocation(ReportTimeZone)
	if err != nil {
		loc = time.UTC
	}
	start := from.In(loc)
	out := []string{}
	for cur := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, loc); cur.Before(to); cur = cur.AddDate(0, 0, 1) {
		out = append(out, cur.Format(time.DateOnly))
	}
	return out
}

// ActivityBucket counts broker trades received in one minute.
type ActivityBucket struct {
	At     time.Time `json:"at"`
	Trades int64     `json:"trades"`
}

type Activity struct {
	WindowMinutes  int              `json:"window_minutes"`
	Trades         int64            `json:"trades"`
	ActiveAccounts int64            `json:"active_accounts"`
	Buckets        []ActivityBucket `json:"buckets"`
}

// Activity reports broker trades received per minute over the last minutes for the tenants in scope (nil = all).
func (r *Repository) Activity(ctx context.Context, scope []uuid.UUID, minutes int, now time.Time) (*Activity, error) {
	end := now.Truncate(time.Minute).Add(time.Minute)
	since := end.Add(-time.Duration(minutes) * time.Minute)
	a := &Activity{WindowMinutes: minutes}
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*), COUNT(DISTINCT trading_account_id) FROM transactions WHERE received_at >= $1 AND `+inScope("tenant_id", 2), since, scope).
		Scan(&a.Trades, &a.ActiveAccounts); err != nil {
		return nil, err
	}
	rows, err := r.db.Query(ctx, `SELECT date_trunc('minute', received_at), COUNT(*) FROM transactions
		WHERE received_at >= $1 AND `+inScope("tenant_id", 2)+` GROUP BY 1`, since, scope)
	if err != nil {
		return nil, err
	}
	counts := map[int64]int64{}
	if err := scanEach(rows, func(row pgx.Rows) error {
		var at time.Time
		var n int64
		if err := row.Scan(&at, &n); err != nil {
			return err
		}
		counts[at.Unix()] = n
		return nil
	}); err != nil {
		return nil, err
	}
	for t := since; t.Before(end); t = t.Add(time.Minute) {
		a.Buckets = append(a.Buckets, ActivityBucket{At: t.UTC(), Trades: counts[t.Unix()]})
	}
	return a, nil
}

func sprintf(format string, a ...any) string { return fmt.Sprintf(format, a...) }
