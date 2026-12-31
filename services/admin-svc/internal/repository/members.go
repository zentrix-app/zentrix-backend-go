package repository

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// memberColumns aggregates only the members already chosen in the page CTE.
var memberColumns = `
SELECT tu.id, tu.tenant_id, t.code, u.id, tu.external_user_uuid, ` + signedIn("u") + `, ` + memberName("tu") + `, ` + memberEmail("tu", "u") + `, tu.role, tu.status,
       tu.parent_tenant_user_id, ` + memberName("ptu") + `, tu.linked_at, tu.created_at,
       COALESCE(acc.numbers, '{}'), COALESCE(tr.trades, 0), COALESCE(tr.lots, 0), COALESCE(tr.month_lots, 0), COALESCE(tr.rebate, 0),
       COALESCE(cm.commission, 0), COALESCE(cm.recalled, 0), COALESCE(wa.available_balance, 0), COALESCE(wa.pending_balance, 0),
       COALESCE(wa.total_withdrawn, 0), tr.last_at, wa.status, wa.frozen_reason,
       COALESCE(wa.held_balance, 0), tu.status_reason
FROM page p
JOIN tenant_users tu ON tu.id = p.id
JOIN tenants t ON t.id = tu.tenant_id
JOIN users u ON u.id = tu.user_id
LEFT JOIN tenant_users ptu ON ptu.id = tu.parent_tenant_user_id
LEFT JOIN LATERAL (
  SELECT ARRAY_AGG(account_number ORDER BY created_at) AS numbers
  FROM trading_accounts ta WHERE ta.tenant_user_id = tu.id) acc ON TRUE
LEFT JOIN LATERAL (
  SELECT COUNT(*) FILTER (WHERE type = 'TRADE') AS trades,
         SUM(lots) FILTER (WHERE type = 'TRADE') AS lots,
         SUM(lots) FILTER (WHERE type = 'TRADE' AND close_time >= ` + monthStart + `) AS month_lots,
         SUM(rebate_usd) AS rebate, MAX(close_time) AS last_at
  FROM (
    -- tradesql.Owner as two index lookups; as one condition every member would scan all trades that name nobody.
    SELECT type, lots, close_time, rebate_usd FROM transactions WHERE tenant_user_id = tu.id
    UNION ALL
    SELECT x.type, x.lots, x.close_time, x.rebate_usd
    FROM trading_accounts ta JOIN transactions x ON x.trading_account_id = ta.id
    WHERE ta.tenant_user_id = tu.id AND x.tenant_user_id IS NULL
  ) own) tr ON TRUE
LEFT JOIN LATERAL (
  SELECT SUM(commission_amount) AS commission, -SUM(commission_amount) FILTER (WHERE commission_amount < 0) AS recalled
  FROM commission_transactions ct WHERE ct.beneficiary_tenant_user_id = tu.id) cm ON TRUE
LEFT JOIN wallet_accounts wa ON wa.tenant_user_id = tu.id AND wa.currency = 'USD'
ORDER BY p.code, p.role, p.created_at, p.id`

// ListMembers returns tenant users with their accounts, earnings and wallet; Search matches name, email, client id or account.
func (r *Repository) ListMembers(ctx context.Context, f Filter) ([]Member, int64, error) {
	var w where
	w.scope("tu.tenant_id", f)
	if f.Role != "" {
		w.add("tu.role = %s", f.Role)
	}
	if f.Status != "" {
		w.add("tu.status = %s", f.Status)
	}
	w.search(f.Search, memberName("tu"), memberEmail("tu", "u"), "tu.external_user_uuid",
		"(SELECT STRING_AGG(account_number, ' ') FROM trading_accounts ta2 WHERE ta2.tenant_user_id = tu.id)")
	base := " FROM tenant_users tu JOIN users u ON u.id = tu.user_id JOIN tenants t ON t.id = tu.tenant_id " + w.sql()
	var total int64
	if err := r.db.QueryRow(ctx, "SELECT COUNT(*)"+base, w.args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	page := "WITH page AS (SELECT tu.id, t.code, tu.role, tu.created_at" + base +
		" ORDER BY t.code, tu.role, tu.created_at, tu.id " + w.page(f) + ")"
	rows, err := r.db.Query(ctx, page+memberColumns, w.args...)
	if err != nil {
		return nil, 0, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Member, error) {
		var m Member
		err := row.Scan(&m.TenantUserID, &m.TenantID, &m.TenantCode, &m.UserID, &m.ClientID, &m.SignedIn, &m.Name, &m.Email, &m.Role,
			&m.Status, &m.ParentTenantUserID, &m.ParentName, &m.LinkedAt, &m.CreatedAt,
			&m.Accounts, &m.Trades, &m.Lots, &m.MonthLots, &m.RebateUSD, &m.CommissionUSD, &m.CommissionRecalledUSD,
			&m.AvailableBalance, &m.PendingBalance, &m.TotalWithdrawn, &m.LastTradeAt,
			&m.WalletStatus, &m.FrozenReason, &m.HeldBalance, &m.StatusReason)
		return m, err
	})
	return list, total, err
}

// queryUnowned aggregates trades only for the accounts already chosen in the page CTE.
const queryUnowned = `
SELECT ta.id, ta.tenant_id, t.code, ta.account_number, ta.external_client_id, ta.platform, ta.account_type,
       ta.currency, ta.created_at, COUNT(x.id) FILTER (WHERE x.type = 'TRADE'), COALESCE(SUM(x.rebate_usd), 0),
       MAX(x.close_time), COALESCE(SUM(x.lots) FILTER (WHERE x.type = 'TRADE' AND x.close_time >= ` + monthStart + `), 0)
FROM page p
JOIN trading_accounts ta ON ta.id = p.id
JOIN tenants t ON t.id = ta.tenant_id
LEFT JOIN transactions x ON x.trading_account_id = ta.id
GROUP BY ta.id, t.code
ORDER BY ta.created_at DESC, ta.id`

// ListUnownedAccounts returns MT accounts the broker reported that no member has linked yet.
func (r *Repository) ListUnownedAccounts(ctx context.Context, f Filter) ([]UnownedAccount, int64, error) {
	w := where{conds: []string{"ta.tenant_user_id IS NULL"}}
	w.scope("ta.tenant_id", f)
	w.search(f.Search, "ta.account_number", "ta.external_client_id")
	base := " FROM trading_accounts ta " + w.sql()
	var total int64
	if err := r.db.QueryRow(ctx, "SELECT COUNT(*)"+base, w.args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	page := "WITH page AS (SELECT ta.id" + base + " ORDER BY ta.created_at DESC, ta.id " + w.page(f) + ")"
	rows, err := r.db.Query(ctx, page+queryUnowned, w.args...)
	if err != nil {
		return nil, 0, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (UnownedAccount, error) {
		var a UnownedAccount
		err := row.Scan(&a.ID, &a.TenantID, &a.TenantCode, &a.AccountNumber, &a.ExternalClientID, &a.Platform,
			&a.AccountType, &a.Currency, &a.CreatedAt, &a.Trades, &a.RebateUSD, &a.LastTradeAt, &a.MonthLots)
		return a, err
	})
	return list, total, err
}
