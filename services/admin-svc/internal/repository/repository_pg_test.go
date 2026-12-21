//go:build pgintegration

// Runs against a database migrated with every file in migrations/:
//
//	ADMIN_PG_TEST_DSN=postgres://... go test -tags pgintegration ./internal/repository/
package repository

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

type seeded struct {
	tenant             uuid.UUID
	f0, f1, f2         uuid.UUID
	ownedAcc, freeAcc  uuid.UUID
	trade1, trade2, cb uuid.UUID
	withdrawal         uuid.UUID
}

func mustExec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%v\n%s", err, sql)
	}
}

func member(t *testing.T, pool *pgxpool.Pool, tenant uuid.UUID, role, name string, parent *uuid.UUID, ref *string) uuid.UUID {
	t.Helper()
	var uid int64
	if err := pool.QueryRow(context.Background(), `INSERT INTO users (name, email) VALUES ($1, $2) RETURNING id`,
		name, uuid.NewString()+"@sim.local").Scan(&uid); err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	mustExec(t, pool, `INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role, parent_tenant_user_id, referral_code)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, tenant, uid, id.String(), role, parent, ref)
	return id
}

// seed builds one tenant: F0 > F1 > F2, two trades and a clawback on the F2's account, one unowned account,
// commission splits, a statement, a partner client and a withdrawal waiting for review.
func seed(t *testing.T, pool *pgxpool.Pool, now time.Time) seeded {
	s := seeded{tenant: uuid.New()}
	mustExec(t, pool, `INSERT INTO tenants (id, code, name, sso_issuer, sso_client_id) VALUES ($1, $2, 'Sim Broker', 'https://idp', 'cid')`,
		s.tenant, "t"+s.tenant.String()[:8])
	ref := "LAN" + s.tenant.String()[:4]
	s.f0 = member(t, pool, s.tenant, "F0", "Minh", nil, nil)
	s.f1 = member(t, pool, s.tenant, "F1", "Lan", &s.f0, &ref)
	s.f2 = member(t, pool, s.tenant, "F2", "An", &s.f1, nil)

	s.ownedAcc, s.freeAcc = uuid.New(), uuid.New()
	mustExec(t, pool, `INSERT INTO trading_accounts (id, tenant_id, tenant_user_id, external_client_id, account_number, platform)
		VALUES ($1, $2, $3, 'sim-an', $4, 'MT5'), ($5, $2, NULL, 'sim-x', $6, 'MT5')`,
		s.ownedAcc, s.tenant, s.f2, "512"+s.tenant.String()[:5], s.freeAcc, "999"+s.tenant.String()[:5])
	mustExec(t, pool, `INSERT INTO broker_clients (tenant_id, external_client_id, is_partner, partner_code, reported_at)
		VALUES ($1, 'sim-minh', TRUE, 'P-MINH', $2)`, s.tenant, now)

	s.trade1, s.trade2, s.cb = uuid.New(), uuid.New(), uuid.New()
	mustExec(t, pool, `INSERT INTO transactions (id, tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type,
		original_transaction_id, symbol, lots, close_time, rebate_amount, rebate_usd, status, received_at) VALUES
		($1, $4, $5, $6, 'T1', 'TRADE', NULL, 'EURUSD', 5, $7, 40, 40, 'PROCESSED', $7),
		($2, $4, $5, $6, 'T2', 'TRADE', NULL, 'XAUUSD', 2, $8, 16, 16, 'PROCESSED', $8),
		($3, $4, $5, $6, 'CB1', 'CLAWBACK', $1, 'EURUSD', 0, $8, -10, -10, 'PROCESSED', $8)`,
		s.trade1, s.trade2, s.cb, s.tenant, s.f2, s.ownedAcc, now.Add(-48*time.Hour), now.Add(-time.Hour))
	mustExec(t, pool, `INSERT INTO commission_transactions (tenant_id, transaction_id, beneficiary_tenant_user_id, role, base_amount, commission_amount, created_at) VALUES
		($1, $2, $3, 'F0', 40, 20, $7), ($1, $2, $4, 'F1', 40, 8.8, $7), ($1, $2, $5, 'F2', 40, 11.2, $7),
		($1, $6, $4, 'F1', -10, -2.2, $8)`, s.tenant, s.trade1, s.f0, s.f1, s.f2, s.cb, now.Add(-48*time.Hour), now.Add(-time.Hour))

	wallet, userWallet := uuid.New(), uuid.New()
	mustExec(t, pool, `INSERT INTO wallet_accounts (id, tenant_id, tenant_user_id, available_balance, pending_balance)
		VALUES ($1, $2, $3, 1.2, 10)`, wallet, s.tenant, s.f2)
	mustExec(t, pool, `INSERT INTO user_wallets (id, tenant_id, tenant_user_id, wallet_address, status, is_default)
		VALUES ($1, $2, $3, '0x3996d1e25b279a7e48e2fa831813a61866c66eb7', 'ACTIVE', TRUE)`, userWallet, s.tenant, s.f2)
	s.withdrawal = uuid.New()
	mustExec(t, pool, `INSERT INTO withdrawals (id, tenant_id, tenant_user_id, wallet_account_id, user_wallet_id, amount, receive_amount,
		wallet_address, status, tx_hash, idempotency_key, requested_at) VALUES
		($1, $2, $3, $4, $5, 10, 9.8, '0x3996d1e25b279a7e48e2fa831813a61866c66eb7', 'NEEDS_REVIEW', '0xabc', $6, $7)`,
		s.withdrawal, s.tenant, s.f2, wallet, userWallet, uuid.NewString()[:32], now.Add(-30*time.Minute))
	mustExec(t, pool, `INSERT INTO payout_transactions (withdrawal_id, tenant_id, tenant_user_id, to_address, amount, fee, receive_amount,
		tx_hash, status, broadcast_at, updated_at) VALUES ($1, $2, $3, '0x3996d1e25b279a7e48e2fa831813a61866c66eb7', 10, 0.2, 9.8,
		'0xabc', 'BROADCAST', $4, $4)`, s.withdrawal, s.tenant, s.f2, now.Add(-29*time.Minute))
	mustExec(t, pool, `INSERT INTO broker_statements (tenant_id, statement_date, source, status, lines_total, lines_accepted, lines_rejected, received_at)
		VALUES ($1, $2::date, 'PULL', 'PARTIAL', 10, 9, 1, $3)`, s.tenant, now.Add(-24*time.Hour).Format(time.DateOnly), now)
	return s
}

func open(t *testing.T) *pgxpool.Pool {
	dsn := os.Getenv("ADMIN_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("ADMIN_PG_TEST_DSN not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func eq(t *testing.T, what string, got decimal.Decimal, want string) {
	t.Helper()
	if !got.Equal(decimal.RequireFromString(want)) {
		t.Errorf("%s = %s, want %s", what, got, want)
	}
}

func TestPG_AdminReadsBrokerData(t *testing.T) {
	pool := open(t)
	ctx := context.Background()
	now := time.Now().UTC()
	s := seed(t, pool, now)
	repo := New(pool)
	f := Filter{TenantID: &s.tenant, Limit: 50}

	tenant, err := repo.GetTenant(ctx, s.tenant, 30, now)
	if err != nil {
		t.Fatal(err)
	}
	if tenant.Members != (MemberCounts{F0: 1, F1: 1, F2: 1, Total: 3}) || tenant.TradingAccounts != 2 || tenant.UnownedAccounts != 1 ||
		tenant.PartnerClients != 1 || !tenant.SSOConfigured || tenant.F0 == nil || tenant.F0.Name != "Minh" ||
		tenant.WithdrawalsInReview != 1 || tenant.LastStatement == nil || tenant.LastStatement.Status != "PARTIAL" {
		t.Fatalf("tenant = %+v", tenant)
	}
	if tenant.Window.Trades != 2 {
		t.Errorf("window trades = %d, want 2", tenant.Window.Trades)
	}
	eq(t, "window rebate", tenant.Window.RebateUSD, "56")
	eq(t, "window clawback", tenant.Window.ClawbackUSD, "10")
	eq(t, "window commission", tenant.Window.CommissionUSD, "37.8")
	all, err := repo.ListTenants(ctx, 30, now)
	if err != nil || len(all) == 0 {
		t.Fatalf("list tenants: %v %d", err, len(all))
	}

	members, total, err := repo.ListMembers(ctx, f)
	if err != nil || total != 3 || len(members) != 3 {
		t.Fatalf("members: %v total=%d len=%d", err, total, len(members))
	}
	for _, m := range members {
		if m.TenantUserID != s.f2 {
			continue
		}
		if len(m.Accounts) != 1 || m.Trades != 2 || m.ParentName == nil || *m.ParentName != "Lan" {
			t.Errorf("F2 member = %+v", m)
		}
		eq(t, "F2 rebate", m.RebateUSD, "46")
		eq(t, "F2 commission", m.CommissionUSD, "11.2")
		eq(t, "F2 available", m.AvailableBalance, "1.2")
	}
	byAccount, n, err := repo.ListMembers(ctx, Filter{TenantID: &s.tenant, Search: "512" + s.tenant.String()[:5], Limit: 10})
	if err != nil || n != 1 || byAccount[0].TenantUserID != s.f2 {
		t.Fatalf("search by account: %v %d", err, n)
	}

	unowned, err := repo.ListUnownedAccounts(ctx, f)
	if err != nil || len(unowned) != 1 || unowned[0].ID != s.freeAcc {
		t.Fatalf("unowned = %+v %v", unowned, err)
	}

	trades, total, err := repo.ListTrades(ctx, Filter{TenantID: &s.tenant, Type: "TRADE", Limit: 10})
	if err != nil || total != 2 || trades[0].Ticket != "T2" {
		t.Fatalf("trades: %v total=%d %+v", err, total, trades)
	}
	eq(t, "T1 commission", trades[1].CommissionUSD, "40")

	wds, total, err := repo.ListWithdrawals(ctx, Filter{TenantID: &s.tenant, Status: "NEEDS_REVIEW", Limit: 10})
	if err != nil || total != 1 || wds[0].Payout == nil || wds[0].Payout.Status != "BROADCAST" || wds[0].UserName != "An" {
		t.Fatalf("withdrawals: %v total=%d %+v", err, total, wds)
	}
	summary, err := repo.WithdrawalSummary(ctx, f)
	if err != nil || len(summary) != 1 || summary[0].Count != 1 {
		t.Fatalf("summary = %+v %v", summary, err)
	}

	stmts, total, err := repo.ListStatements(ctx, f)
	if err != nil || total != 1 || stmts[0].LinesRejected != 1 {
		t.Fatalf("statements: %v %d", err, total)
	}

	from, to := now.AddDate(0, 0, -7), now.Add(time.Minute)
	a, err := repo.Analytics(ctx, &s.tenant, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if a.Totals.Trades != 2 || a.Totals.NewMembers != 3 || a.Totals.WithdrawalsCount != 1 || a.Totals.ActiveAccounts != 1 ||
		len(a.ByTenant) != 1 || len(a.BySymbol) != 2 || a.BySymbol[0].Key != "EURUSD" || len(a.Daily) < 7 {
		t.Fatalf("analytics = %+v", a.Totals)
	}
	eq(t, "analytics rebate", a.Totals.RebateUSD, "56")
	eq(t, "analytics commission", a.Totals.CommissionUSD, "37.8")
	var daily decimal.Decimal
	for _, d := range a.Daily {
		daily = daily.Add(d.RebateUSD)
	}
	eq(t, "sum of daily rebate", daily, "56")

	agents, err := repo.ListAgents(ctx, &s.tenant, from, to)
	if err != nil || len(agents) != 1 || agents[0].TenantUserID != s.f1 || agents[0].Traders != 1 || agents[0].ActiveTraders != 1 {
		t.Fatalf("agents = %+v %v", agents, err)
	}
	eq(t, "F1 commission", agents[0].CommissionUSD, "6.6")
	eq(t, "F1 downline lots", agents[0].Lots, "7")

	act, err := repo.Activity(ctx, 120, now)
	if err != nil || len(act.Buckets) != 120 || act.Trades < 2 {
		t.Fatalf("activity = %+v %v", act, err)
	}
}
