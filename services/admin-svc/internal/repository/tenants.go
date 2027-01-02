package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
)

var (
	// ErrNotFound is returned when a single row lookup finds nothing.
	ErrNotFound = errors.New("not found")
	// ErrConflict means the row's current state does not allow the change.
	ErrConflict = errors.New("conflict")
	// ErrInvalid means the input is well formed but breaks a business rule.
	ErrInvalid = errors.New("invalid")
)

// DB is a pool that can also open transactions, as *pgxpool.Pool does.
type DB interface {
	database.DBTX
	database.Transactor
}

// Repository reads broker-sourced data and owns plans, subscriptions, invoices and feature flags.
type Repository struct {
	db       DB
	outbox   database.OutboxRepository
	scans    scanNotices
	released releasedSums
}

func New(db DB) *Repository {
	return &Repository{db: db, outbox: database.NewOutboxRepository(nil), released: releasedSums{sums: map[uuid.UUID]decimal.Decimal{}}}
}

// q is the transaction in ctx when there is one, else the pool.
func (r *Repository) q(ctx context.Context) database.DBTX {
	return database.ResolveExecutor(ctx, r.db, nil)
}

// inTx runs fn in one transaction, so a write and its audit entry commit together.
func (r *Repository) inTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return database.WithinTransaction(ctx, r.db, fn)
}

// queryTenants windows every figure, commission included, by the trade's close_time.
var queryTenants = `
SELECT t.id, t.code, t.name, t.status, t.billing_email, t.created_at,
       (t.sso_issuer <> '' AND t.sso_client_id <> '') AS sso_configured,
       m.f0, m.f1, m.f2, m.total, m.unlinked,
       a.total, a.unowned,
       (SELECT COUNT(*) FROM broker_clients bc WHERE bc.tenant_id = t.id AND bc.is_partner),
       f0.id, f0.external_user_uuid, ` + memberName("f0") + `, ` + memberEmail("f0", "f0u") + `, COALESCE(f0.linked_at, f0.created_at),
       ARRAY(SELECT ` + memberName("m0") + ` FROM tenant_users m0 WHERE m0.tenant_id = t.id AND m0.role = 'F0' ORDER BY m0.created_at, m0.id),
       (SELECT MAX(received_at) FROM transactions x WHERE x.tenant_id = t.id),
       st.statement_date::text, st.status, st.source, st.received_at,
       w.trades, w.lots, w.rebate, w.clawback,
       c.total, c.recalled, c.f0, c.f1, c.f2,
       (SELECT COALESCE(SUM(ct.commission_amount), 0) FROM transactions cx
         JOIN commission_transactions ct ON ct.transaction_id = cx.id
         WHERE cx.tenant_id = t.id AND cx.close_time >= ` + monthStart + `),
       (SELECT COUNT(*) FROM withdrawals wd WHERE wd.tenant_id = t.id AND wd.status = 'NEEDS_REVIEW'),
       (SELECT COUNT(*) FROM withdrawals wd WHERE wd.tenant_id = t.id AND wd.status = 'PENDING_APPROVAL'),
       wp.n, wp.amount
FROM tenants t
CROSS JOIN LATERAL (
  SELECT COUNT(*) FILTER (WHERE role = 'F0') AS f0, COUNT(*) FILTER (WHERE role = 'F1') AS f1,
         COUNT(*) FILTER (WHERE role = 'F2') AS f2, COUNT(*) AS total,
         COUNT(*) FILTER (WHERE role = 'F2' AND parent_tenant_user_id IS NULL) AS unlinked
  FROM tenant_users tu WHERE tu.tenant_id = t.id) m
CROSS JOIN LATERAL (
  SELECT COUNT(*) AS n, COALESCE(SUM(amount), 0) AS amount
  FROM withdrawals wd WHERE wd.tenant_id = t.id AND wd.status IN ('PENDING', 'BROADCAST')) wp
CROSS JOIN LATERAL (
  SELECT COUNT(*) AS total, COUNT(*) FILTER (WHERE tenant_user_id IS NULL) AS unowned
  FROM trading_accounts ta WHERE ta.tenant_id = t.id) a
CROSS JOIN LATERAL (
  SELECT COUNT(*) FILTER (WHERE type = 'TRADE') AS trades,
         COALESCE(SUM(lots) FILTER (WHERE type = 'TRADE'), 0) AS lots,
         COALESCE(SUM(rebate_usd) FILTER (WHERE type = 'TRADE' AND status <> 'PENDING'), 0) AS rebate,
         COALESCE(SUM(-rebate_usd) FILTER (WHERE type = 'CLAWBACK'), 0) AS clawback
  FROM transactions x WHERE x.tenant_id = t.id AND x.close_time >= $1) w
CROSS JOIN LATERAL (
  SELECT COALESCE(SUM(ct.commission_amount), 0) AS total, COALESCE(-SUM(ct.commission_amount) FILTER (WHERE ct.commission_amount < 0), 0) AS recalled, ` + roleShares + `
  FROM transactions cx JOIN commission_transactions ct ON ct.transaction_id = cx.id
  WHERE cx.tenant_id = t.id AND cx.close_time >= $1) c
LEFT JOIN LATERAL ( -- the oldest of them; m.f0 counts all
  SELECT * FROM tenant_users WHERE tenant_id = t.id AND role = 'F0' ORDER BY created_at, id LIMIT 1) f0 ON TRUE
LEFT JOIN users f0u ON f0u.id = f0.user_id
LEFT JOIN LATERAL (
  SELECT statement_date, status, source, received_at FROM broker_statements bs
  WHERE bs.tenant_id = t.id ORDER BY statement_date DESC, received_at DESC LIMIT 1) st ON TRUE
`

// ListTenants returns the tenants in scope (nil = all); window sums cover the last days days.
func (r *Repository) ListTenants(ctx context.Context, scope []uuid.UUID, days int, now time.Time) ([]Tenant, error) {
	return r.tenants(ctx, queryTenants+" WHERE "+inScope("t.id", 2)+" ORDER BY t.created_at", days, now, scope)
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
		var f0Client, f0Name, f0Email *string
		var f0Since *time.Time
		var stDate, stStatus, stSource *string
		var stAt *time.Time
		err := row.Scan(&t.ID, &t.Code, &t.Name, &t.Status, &t.BillingEmail, &t.CreatedAt, &t.SSOConfigured,
			&t.Members.F0, &t.Members.F1, &t.Members.F2, &t.Members.Total, &t.Members.Unlinked,
			&t.TradingAccounts, &t.UnownedAccounts, &t.PartnerClients,
			&f0ID, &f0Client, &f0Name, &f0Email, &f0Since, &t.F0Names, &t.LastTradeReceivedAt,
			&stDate, &stStatus, &stSource, &stAt,
			&t.Window.Trades, &t.Window.Lots, &t.Window.RebateUSD, &t.Window.ClawbackUSD, &t.Window.CommissionUSD, &t.Window.CommissionRecalledUSD,
			&t.Window.Shares.F0USD, &t.Window.Shares.F1USD, &t.Window.Shares.F2USD,
			&t.Window.MonthCommissionUSD, &t.WithdrawalsInReview, &t.WithdrawalsPendingApproval,
			&t.WithdrawalsInProgress, &t.WithdrawalsInProgressAmount)
		if f0ID != nil && f0Since != nil {
			t.F0 = &TenantF0{TenantUserID: *f0ID, ClientID: deref(f0Client), Name: deref(f0Name), Email: deref(f0Email),
				Since: *f0Since}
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
