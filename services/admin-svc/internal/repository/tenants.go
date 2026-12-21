package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
)

// ErrNotFound is returned when a single row lookup finds nothing.
var ErrNotFound = errors.New("not found")

// Repository reads broker-sourced data across every tenant; it never writes.
type Repository struct {
	db database.DBTX
}

func New(db database.DBTX) *Repository {
	return &Repository{db: db}
}

const queryTenants = `
SELECT t.id, t.code, t.name, t.status, t.created_at,
       (t.sso_issuer <> '' AND t.sso_client_id <> '') AS sso_configured,
       m.f0, m.f1, m.f2, m.total,
       a.total, a.unowned,
       (SELECT COUNT(*) FROM broker_clients bc WHERE bc.tenant_id = t.id AND bc.is_partner),
       f0.id, f0u.name, f0u.email, f0.referral_code,
       (SELECT MAX(received_at) FROM transactions x WHERE x.tenant_id = t.id),
       st.statement_date::text, st.status, st.source, st.received_at,
       w.trades, w.lots, w.rebate, w.clawback,
       (SELECT COALESCE(SUM(ct.commission_amount), 0) FROM commission_transactions ct
         WHERE ct.tenant_id = t.id AND ct.created_at >= $1),
       (SELECT COUNT(*) FROM withdrawals wd WHERE wd.tenant_id = t.id AND wd.status = 'NEEDS_REVIEW'),
       (SELECT COUNT(*) FROM withdrawals wd WHERE wd.tenant_id = t.id AND wd.status IN ('PENDING', 'BROADCAST'))
FROM tenants t
CROSS JOIN LATERAL (
  SELECT COUNT(*) FILTER (WHERE role = 'F0') AS f0, COUNT(*) FILTER (WHERE role = 'F1') AS f1,
         COUNT(*) FILTER (WHERE role = 'F2') AS f2, COUNT(*) AS total
  FROM tenant_users tu WHERE tu.tenant_id = t.id) m
CROSS JOIN LATERAL (
  SELECT COUNT(*) AS total, COUNT(*) FILTER (WHERE tenant_user_id IS NULL) AS unowned
  FROM trading_accounts ta WHERE ta.tenant_id = t.id) a
CROSS JOIN LATERAL (
  SELECT COUNT(*) FILTER (WHERE type = 'TRADE') AS trades,
         COALESCE(SUM(lots) FILTER (WHERE type = 'TRADE'), 0) AS lots,
         COALESCE(SUM(rebate_usd) FILTER (WHERE type = 'TRADE'), 0) AS rebate,
         COALESCE(SUM(-rebate_usd) FILTER (WHERE type = 'CLAWBACK'), 0) AS clawback
  FROM transactions x WHERE x.tenant_id = t.id AND x.close_time >= $1) w
LEFT JOIN tenant_users f0 ON f0.tenant_id = t.id AND f0.role = 'F0'
LEFT JOIN users f0u ON f0u.id = f0.user_id
LEFT JOIN LATERAL (
  SELECT statement_date, status, source, received_at FROM broker_statements bs
  WHERE bs.tenant_id = t.id ORDER BY statement_date DESC, received_at DESC LIMIT 1) st ON TRUE
`

// ListTenants returns every tenant; window sums cover the last days days.
func (r *Repository) ListTenants(ctx context.Context, days int, now time.Time) ([]Tenant, error) {
	return r.tenants(ctx, queryTenants+" ORDER BY t.created_at", days, now)
}

func (r *Repository) GetTenant(ctx context.Context, id uuid.UUID, days int, now time.Time) (*Tenant, error) {
	list, err := r.tenants(ctx, queryTenants+" WHERE t.id = $2", days, now, id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrNotFound
	}
	return &list[0], nil
}

func (r *Repository) tenants(ctx context.Context, sql string, days int, now time.Time, extra ...any) ([]Tenant, error) {
	rows, err := r.db.Query(ctx, sql, append([]any{now.AddDate(0, 0, -days)}, extra...)...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Tenant, error) {
		t := Tenant{Window: TenantWindow{Days: days}}
		var f0ID *uuid.UUID
		var f0Name, f0Email *string
		var f0Ref *string
		var stDate, stStatus, stSource *string
		var stAt *time.Time
		err := row.Scan(&t.ID, &t.Code, &t.Name, &t.Status, &t.CreatedAt, &t.SSOConfigured,
			&t.Members.F0, &t.Members.F1, &t.Members.F2, &t.Members.Total,
			&t.TradingAccounts, &t.UnownedAccounts, &t.PartnerClients,
			&f0ID, &f0Name, &f0Email, &f0Ref, &t.LastTradeReceivedAt,
			&stDate, &stStatus, &stSource, &stAt,
			&t.Window.Trades, &t.Window.Lots, &t.Window.RebateUSD, &t.Window.ClawbackUSD, &t.Window.CommissionUSD,
			&t.WithdrawalsInReview, &t.WithdrawalsInProgress)
		if f0ID != nil {
			t.F0 = &TenantF0{TenantUserID: *f0ID, Name: deref(f0Name), Email: deref(f0Email), ReferralCode: f0Ref}
		}
		if stDate != nil && stAt != nil {
			t.LastStatement = &StatementBrief{Date: *stDate, Status: deref(stStatus), Source: deref(stSource), ReceivedAt: *stAt}
		}
		return t, err
	})
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
