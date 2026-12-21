package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// Agent is an F1 ranked by what its downline traded in a window.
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
}

const queryAgents = `
SELECT f1.id, f1.tenant_id, t.code, u.name, u.email, f1.referral_code, f1.created_at,
       (SELECT COUNT(*) FROM tenant_users c WHERE c.parent_tenant_user_id = f1.id),
       COUNT(DISTINCT x.tenant_user_id) FILTER (WHERE x.type = 'TRADE' AND x.tenant_user_id <> f1.id),
       ` + tradeSums + `,
       (SELECT COALESCE(SUM(commission_amount), 0) FROM commission_transactions ct
         WHERE ct.beneficiary_tenant_user_id = f1.id AND ct.created_at >= $1 AND ct.created_at < $2),
       (SELECT COALESCE(SUM(commission_amount), 0) FROM commission_transactions ct
         WHERE ct.beneficiary_tenant_user_id = f1.id AND ct.created_at >= $3 AND ct.created_at < $1)
FROM tenant_users f1
JOIN tenants t ON t.id = f1.tenant_id
JOIN users u ON u.id = f1.user_id
LEFT JOIN transactions x ON x.close_time >= $1 AND x.close_time < $2 AND x.tenant_user_id IN (
  SELECT d.id FROM tenant_users d WHERE d.id = f1.id OR d.parent_tenant_user_id = f1.id)
WHERE f1.role = 'F1' %s
GROUP BY f1.id, t.code, u.name, u.email
ORDER BY 14 DESC, 11 DESC, u.name`

// ListAgents ranks F1 agents by commission earned in [from, to); the previous window of equal length feeds the change.
func (r *Repository) ListAgents(ctx context.Context, tenantID *uuid.UUID, from, to time.Time) ([]Agent, error) {
	args := []any{from, to, from.Add(-to.Sub(from))}
	cond := ""
	if tenantID != nil {
		args = append(args, *tenantID)
		cond = "AND f1.tenant_id = $4"
	}
	rows, err := r.db.Query(ctx, fmt.Sprintf(queryAgents, cond), args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Agent, error) {
		var a Agent
		err := row.Scan(&a.TenantUserID, &a.TenantID, &a.TenantCode, &a.Name, &a.Email, &a.ReferralCode, &a.JoinedAt,
			&a.Traders, &a.ActiveTraders, &a.Trades, &a.Lots, &a.RebateUSD, &a.ClawbackUSD,
			&a.CommissionUSD, &a.PrevCommissionUSD)
		return a, err
	})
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

// Activity reports broker trades received per minute over the last minutes.
func (r *Repository) Activity(ctx context.Context, minutes int, now time.Time) (*Activity, error) {
	end := now.Truncate(time.Minute).Add(time.Minute)
	since := end.Add(-time.Duration(minutes) * time.Minute)
	a := &Activity{WindowMinutes: minutes}
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*), COUNT(DISTINCT trading_account_id) FROM transactions WHERE received_at >= $1`, since).
		Scan(&a.Trades, &a.ActiveAccounts); err != nil {
		return nil, err
	}
	rows, err := r.db.Query(ctx, `SELECT date_trunc('minute', received_at), COUNT(*) FROM transactions
		WHERE received_at >= $1 GROUP BY 1`, since)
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
