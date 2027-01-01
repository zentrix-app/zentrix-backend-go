//go:build pgintegration

// Runs against a database migrated with every file in migrations/:
//
//	ADMIN_PG_TEST_DSN=postgres://... go test -tags pgintegration ./internal/repository/
package repository

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
)

type seeded struct {
	code               string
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

func member(t *testing.T, pool *pgxpool.Pool, tenant uuid.UUID, role, name string, parent *uuid.UUID) uuid.UUID {
	t.Helper()
	var uid int64
	if err := pool.QueryRow(context.Background(), `INSERT INTO users (name, email) VALUES ($1, $2) RETURNING id`,
		"shared "+name, uuid.NewString()+"@sim.local").Scan(&uid); err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	mustExec(t, pool, `INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role, parent_tenant_user_id, display_name)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, tenant, uid, id.String(), role, parent, name)
	return id
}

// seed builds one tenant: F0 > F1 > F2, two trades and a clawback on the F2's account, one unowned account,
// commission splits, a statement, a partner client and a withdrawal waiting for review.
func seed(t *testing.T, pool *pgxpool.Pool, now time.Time) seeded {
	s := seeded{tenant: uuid.New()}
	s.code = "t" + s.tenant.String()[:8]
	mustExec(t, pool, `INSERT INTO tenants (id, code, name, sso_issuer, sso_client_id) VALUES ($1, $2, 'Sim Broker', 'https://idp', 'cid')`,
		s.tenant, s.code)
	s.f0 = member(t, pool, s.tenant, "F0", "Minh", nil)
	s.f1 = member(t, pool, s.tenant, "F1", "Lan", &s.f0)
	s.f2 = member(t, pool, s.tenant, "F2", "An", &s.f1)
	member(t, pool, s.tenant, "F2", "Khoa", nil)

	mustExec(t, pool, `INSERT INTO commission_agreements (tenant_id, parent_tenant_user_id, child_tenant_user_id, rate, effective_from, created_by)
		VALUES ($1, $2, $3, 70, $4, $2), ($1, $3, NULL, 40, $4, $3), ($1, $2, $3, 60, $4::timestamptz - INTERVAL '30 days', $2)`,
		s.tenant, s.f0, s.f1, now.AddDate(0, 0, -10))
	mustExec(t, pool, `UPDATE commission_agreements SET effective_to = $2 WHERE tenant_id = $1 AND rate = 60`, s.tenant, now.AddDate(0, 0, -10))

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
	// T2 went through the F1's branch without paying anyone
	mustExec(t, pool, `INSERT INTO commission_transactions (tenant_id, transaction_id, beneficiary_tenant_user_id, role, base_amount, commission_amount) VALUES ($1, $2, $3, 'F1', 16, 0)`,
		s.tenant, s.trade2, s.f1)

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
	// Old trade on a lower-case broker symbol whose F1 commission posted only now: windows go by close_time
	old := uuid.New()
	mustExec(t, pool, `INSERT INTO transactions (id, tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type,
		symbol, lots, close_time, rebate_amount, rebate_usd, status, received_at)
		VALUES ($1, $2, $3, $4, 'T0', 'TRADE', 'xauusd.r', 1, $5, 0, 0, 'PROCESSED', $6)`,
		old, s.tenant, s.f2, s.ownedAcc, now.AddDate(0, 0, -40), now.Add(-time.Hour))
	mustExec(t, pool, `INSERT INTO commission_transactions (tenant_id, transaction_id, beneficiary_tenant_user_id, role, base_amount, commission_amount, created_at)
		VALUES ($1, $2, $3, 'F1', 0, 5, $4)`, s.tenant, old, s.f1, now.Add(-time.Hour))
	mustExec(t, pool, `UPDATE transactions SET f1_tenant_user_id = $2 WHERE tenant_id = $1`, s.tenant, s.f1)
	// A re-pull supersedes the partial receipt for the same day
	day := now.Add(-24 * time.Hour).Format(time.DateOnly)
	mustExec(t, pool, `INSERT INTO broker_statements (tenant_id, statement_date, source, status, lines_total, lines_accepted, lines_rejected, received_at)
		VALUES ($1, $2::date, 'PULL', 'PARTIAL', 10, 9, 1, $3), ($1, $2::date, 'PULL', 'PROCESSED', 10, 10, 0, $4)`,
		s.tenant, day, now.Add(-time.Minute), now)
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
	if tenant.Members != (MemberCounts{F0: 1, F1: 1, F2: 2, Total: 4, Unlinked: 1}) || tenant.TradingAccounts != 2 || tenant.UnownedAccounts != 1 ||
		tenant.PartnerClients != 1 || !tenant.SSOConfigured || tenant.F0 == nil || tenant.F0.Name != "Minh" || tenant.F0.ClientID != s.f0.String() ||
		tenant.WithdrawalsInReview != 1 || tenant.LastStatement == nil || tenant.LastStatement.Status != "PROCESSED" {
		t.Fatalf("tenant = %+v", tenant)
	}
	if tenant.Window.Trades != 2 {
		t.Errorf("window trades = %d, want 2", tenant.Window.Trades)
	}
	eq(t, "window rebate", tenant.Window.RebateUSD, "56")
	eq(t, "window clawback", tenant.Window.ClawbackUSD, "10")
	eq(t, "window commission", tenant.Window.CommissionUSD, "37.8")
	eq(t, "window F0 share", tenant.Window.Shares.F0USD, "20")
	eq(t, "window F1 share", tenant.Window.Shares.F1USD, "6.6")
	eq(t, "window F2 share", tenant.Window.Shares.F2USD, "11.2")
	eq(t, "in-progress withdrawals", tenant.WithdrawalsInProgressAmount, "0")
	all, err := repo.ListTenants(ctx, nil, 30, now)
	if err != nil || len(all) == 0 {
		t.Fatalf("list tenants: %v %d", err, len(all))
	}

	members, total, err := repo.ListMembers(ctx, f)
	if err != nil || total != 4 || len(members) != 4 {
		t.Fatalf("members: %v total=%d len=%d", err, total, len(members))
	}
	for _, m := range members {
		if m.TenantUserID != s.f2 {
			continue
		}
		if len(m.Accounts) != 1 || m.Trades != 3 || m.ParentName == nil || *m.ParentName != "Lan" {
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

	byClient, n, err := repo.ListMembers(ctx, Filter{TenantID: &s.tenant, Search: strings.ToUpper(s.f1.String()), Limit: 10})
	if err != nil || n != 1 || byClient[0].TenantUserID != s.f1 || byClient[0].ClientID != s.f1.String() || !byClient[0].SignedIn {
		t.Fatalf("search by client id: %v %d %+v", err, n, byClient)
	}

	unowned, n, err := repo.ListUnownedAccounts(ctx, f)
	if err != nil || n != 1 || len(unowned) != 1 || unowned[0].ID != s.freeAcc {
		t.Fatalf("unowned = %+v total=%d %v", unowned, n, err)
	}
	if wild, n, err := repo.ListMembers(ctx, Filter{TenantID: &s.tenant, Search: "%", Limit: 10}); err != nil || n != 0 {
		t.Fatalf("search %%: want literal match, got %d rows %v %v", n, wild, err)
	}
	lower, n, err := repo.ListTrades(ctx, Filter{TenantID: &s.tenant, Symbol: "XAUUSD.R", Limit: 10})
	if err != nil || n != 1 || lower[0].Ticket != "T0" {
		t.Fatalf("symbol filter: %v total=%d", err, n)
	}

	trades, total, err := repo.ListTrades(ctx, Filter{TenantID: &s.tenant, Type: "TRADE", Limit: 10})
	if err != nil || total != 3 || trades[0].Ticket != "T2" {
		t.Fatalf("trades: %v total=%d %+v", err, total, trades)
	}
	eq(t, "T1 commission", trades[1].CommissionUSD, "40")
	// T1 paid all three, and its clawback took 2.2 from the F1 only
	shares := trades[1].Shares
	if len(shares) != 3 || shares[0].Role != "F0" || shares[1].TenantUserID != s.f1 || shares[1].Name != "Lan" || shares[2].Role != "F2" {
		t.Fatalf("T1 shares = %+v", shares)
	}
	if trades[1].F1Name == nil || *trades[1].F1Name != "Lan" {
		t.Errorf("T1 F1 name = %v", trades[1].F1Name)
	}
	eq(t, "T1 F1 share", shares[1].AmountUSD, "8.8")
	eq(t, "T1 F1 recalled", shares[1].RecalledUSD, "2.2")
	eq(t, "T1 F2 recalled", shares[2].RecalledUSD, "0")
	recall, _, err := repo.ListTrades(ctx, Filter{TenantID: &s.tenant, Type: "CLAWBACK", Limit: 10})
	if err != nil || len(recall) != 1 || len(recall[0].Shares) != 1 {
		t.Fatalf("clawback shares: %v %+v", err, recall)
	}
	eq(t, "clawback share", recall[0].Shares[0].AmountUSD, "-2.2")

	wds, total, err := repo.ListWithdrawals(ctx, Filter{TenantID: &s.tenant, Status: "NEEDS_REVIEW", Limit: 10})
	if err != nil || total != 1 || wds[0].Payout == nil || wds[0].Payout.Status != "BROADCAST" || wds[0].UserName != "An" {
		t.Fatalf("withdrawals: %v total=%d %+v", err, total, wds)
	}
	summary, err := repo.WithdrawalSummary(ctx, f)
	if err != nil || len(summary) != 1 || summary[0].Count != 1 {
		t.Fatalf("summary = %+v %v", summary, err)
	}

	stmts, total, err := repo.ListStatements(ctx, f)
	if err != nil || total != 2 || stmts[0].Status != "PROCESSED" {
		t.Fatalf("statements: %v %d", err, total)
	}
	latest, total, err := repo.ListStatements(ctx, Filter{TenantID: &s.tenant, Latest: true, Limit: 10})
	if err != nil || total != 1 || latest[0].Status != "PROCESSED" {
		t.Fatalf("latest statements: %v %d", err, total)
	}
	if _, total, err := repo.ListStatements(ctx, Filter{TenantID: &s.tenant, Latest: true, Status: "PARTIAL", Limit: 10}); err != nil || total != 0 {
		t.Fatalf("superseded partial still counted: %v %d", err, total)
	}

	from, to := now.AddDate(0, 0, -7), now.Add(time.Minute)
	facts, err := repo.AnalyticsFacts(ctx, nil, from, to)
	if err != nil {
		t.Fatal(err)
	}
	var commission, clawback, lots decimal.Decimal
	byTier := map[string]decimal.Decimal{}
	for _, c := range facts.Commission {
		if c.Tenant != s.code {
			continue
		}
		if c.Agent != s.f1.String() || c.AccountType != "STANDARD" {
			t.Errorf("commission fact %+v: want agent F1 and STANDARD", c)
		}
		commission, clawback = commission.Add(c.Commission), clawback.Add(c.Clawback)
		byTier[c.Tier] = byTier[c.Tier].Add(c.Commission)
	}
	eq(t, "fact commission", commission, "40")
	eq(t, "fact clawback", clawback, "2.2")
	eq(t, "fact F0 commission", byTier["F0"], "20")
	eq(t, "fact F2 commission", byTier["F2"], "11.2")
	var tradeCount int64
	for _, f := range facts.Trades {
		if f.Tenant == s.code {
			tradeCount += f.Trades
			lots = lots.Add(f.Lots)
			if f.Tier != "F2" || f.Agent != s.f1.String() {
				t.Errorf("trade fact %+v: want F2 trader in F1 branch", f)
			}
		}
	}
	if tradeCount != 2 {
		t.Errorf("fact trades = %d, want 2", tradeCount)
	}
	eq(t, "fact lots", lots, "7")
	var joined, headcount, linked int64
	for _, m := range facts.NewMembers {
		if m.Tenant == s.code {
			joined += m.Count
		}
	}
	for _, m := range facts.MemberTotals {
		if m.Tenant == s.code {
			headcount, linked = headcount+m.Count, linked+m.Linked
		}
	}
	if joined != 4 || headcount != 4 || linked != 3 {
		t.Errorf("members joined=%d total=%d linked=%d, want 4 4 3", joined, headcount, linked)
	}
	var wd []WithdrawalFact
	for _, w := range facts.Withdrawals {
		if w.Tenant == s.code {
			wd = append(wd, w)
		}
	}
	if len(wd) != 1 || wd[0].Count != 1 || wd[0].Large || wd[0].Confirmed != 0 || wd[0].Tier != "F2" {
		t.Errorf("withdrawal facts = %+v", wd)
	}
	var stmt []StatementDay
	for _, d := range facts.Statements {
		if d.Tenant == s.code {
			stmt = append(stmt, d)
		}
	}
	if len(stmt) != 1 || stmt[0].Status != "PROCESSED" {
		t.Errorf("statement days = %+v", stmt)
	}

	agents, err := repo.ListAgents(ctx, []uuid.UUID{s.tenant}, from, to)
	if err != nil || len(agents) != 1 || agents[0].TenantUserID != s.f1 || agents[0].Traders != 1 || agents[0].ActiveTraders != 1 {
		t.Fatalf("agents = %+v %v", agents, err)
	}
	eq(t, "F1 commission", agents[0].CommissionUSD, "6.6")
	eq(t, "F1 downline lots", agents[0].Lots, "7")
	if agents[0].R1 == nil || agents[0].R2 == nil {
		t.Fatalf("agent rates r1=%v r2=%v", agents[0].R1, agents[0].R2)
	}
	eq(t, "F1 R1 (current agreement)", *agents[0].R1, "70")
	eq(t, "F1 R2", *agents[0].R2, "40")
	var trend decimal.Decimal
	for _, v := range agents[0].Trend {
		trend = trend.Add(v)
	}
	eq(t, "F1 trend sum", trend, "6.6")
	if len(agents[0].Trend) != 8 || len(agents[0].TopTraders) != 1 || agents[0].TopTraders[0].Name != "An" {
		t.Fatalf("agent trend len=%d top=%+v", len(agents[0].Trend), agents[0].TopTraders)
	}

	act, err := repo.Activity(ctx, nil, 120, now)
	if err != nil || len(act.Buckets) != 120 || act.Trades < 2 {
		t.Fatalf("activity = %+v %v", act, err)
	}
}

// A repeatable-read transaction keeps rows of other tests out of the platform-wide totals.
func TestPG_SolvencyIgnoresDebts(t *testing.T) {
	pool := open(t)
	repo := New(pool)
	err := database.WithinTransaction(context.Background(), pool, func(ctx context.Context) error {
		if _, err := repo.q(ctx).Exec(ctx, `SET TRANSACTION ISOLATION LEVEL REPEATABLE READ`); err != nil {
			return err
		}
		before, err := repo.Solvency(ctx, nil)
		if err != nil {
			return err
		}
		tenant := uuid.New()
		if _, err := repo.q(ctx).Exec(ctx, `INSERT INTO tenants (id, code, name) VALUES ($1, $2, 'n')`, tenant, "s"+tenant.String()[:12]); err != nil {
			return err
		}
		for i, w := range [][3]string{{"100", "7", "3"}, {"-40", "2", "0"}} {
			var user int64
			if err := repo.q(ctx).QueryRow(ctx, `INSERT INTO users (email) VALUES ($1) RETURNING id`, uuid.NewString()+"@s.local").Scan(&user); err != nil {
				return err
			}
			member := uuid.New()
			if _, err := repo.q(ctx).Exec(ctx, `INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role) VALUES ($1, $2, $3, $4, 'F2')`, member, tenant, user, string(rune('a'+i))); err != nil {
				return err
			}
			if _, err := repo.q(ctx).Exec(ctx, `INSERT INTO wallet_accounts (tenant_id, tenant_user_id, available_balance, pending_balance, held_balance) VALUES ($1, $2, $3, $4, $5)`,
				tenant, member, w[0], w[1], w[2]); err != nil {
				return err
			}
		}
		payable := before.PayableUSD.Add(decimal.NewFromInt(109))
		after, err := repo.Solvency(ctx, &payable)
		if err != nil {
			return err
		}
		eq(t, "available", after.AvailableUSD.Sub(before.AvailableUSD), "100")
		eq(t, "pending", after.PendingUSD.Sub(before.PendingUSD), "9")
		eq(t, "held", after.HeldUSD.Sub(before.HeldUSD), "3")
		eq(t, "payable", after.PayableUSD.Sub(before.PayableUSD), "109")
		if !after.Covered {
			t.Error("a vault holding exactly the payable amount is not covered")
		}
		short := payable.Sub(decimal.New(1, -6))
		if after, err = repo.Solvency(ctx, &short); err == nil && after.Covered {
			t.Error("a short vault is covered")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A trade that arrived before the client's first login names nobody; it belongs to whoever owns the account now.
func TestPG_TradesFromBeforeTheAccountWasClaimed(t *testing.T) {
	pool := open(t)
	ctx, now := context.Background(), time.Now().UTC()
	s := seed(t, pool, now)
	repo := New(pool)
	mustExec(t, pool, `INSERT INTO transactions (tenant_id, trading_account_id, external_transaction_id, symbol, lots, close_time, rebate_amount, rebate_usd, status)
		VALUES ($1, $2, 'EARLY', 'GBPUSD', 7, $3, 9, 9, 'PROCESSED')`, s.tenant, s.freeAcc, now.Add(-time.Hour))
	show := func() (owner *Trade, member Member, lots map[string]string) {
		t.Helper()
		trades, total, err := repo.ListTrades(ctx, Filter{TenantID: &s.tenant, Symbol: "GBPUSD", Limit: 10})
		if err != nil || total != 1 || len(trades) != 1 {
			t.Fatalf("trades: %v total=%d", err, total)
		}
		members, _, err := repo.ListMembers(ctx, Filter{TenantID: &s.tenant, Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range members {
			if m.TenantUserID == s.f2 {
				member = m
			}
		}
		facts, err := repo.AnalyticsFacts(ctx, []uuid.UUID{s.tenant}, now.AddDate(0, 0, -7), now)
		if err != nil {
			t.Fatal(err)
		}
		lots = map[string]string{}
		for _, f := range facts.Trades {
			if f.Symbol == "GBPUSD" {
				lots[f.Tier] = f.Lots.String()
			}
		}
		return &trades[0], member, lots
	}

	trade, before, lots := show()
	if trade.Shares == nil || len(trade.Shares) != 0 {
		t.Errorf("unpaid trade shares = %v, want an empty list", trade.Shares)
	}
	if trade.F1Name != nil {
		t.Errorf("trade without a branch has F1 %q", *trade.F1Name)
	}
	if trade.TenantUserID != nil || trade.UserName != nil || lots[TierUnowned] != "7" || len(lots) != 1 {
		t.Errorf("unclaimed: owner %v %v, lots %v", trade.TenantUserID, trade.UserName, lots)
	}
	mustExec(t, pool, `UPDATE trading_accounts SET tenant_user_id = $2 WHERE id = $1`, s.freeAcc, s.f2)
	trade, after, lots := show()
	if trade.TenantUserID == nil || *trade.TenantUserID != s.f2 || trade.UserName == nil || *trade.UserName != "An" || lots["F2"] != "7" || len(lots) != 1 {
		t.Errorf("claimed: owner %v %v, lots %v", trade.TenantUserID, trade.UserName, lots)
	}
	if after.Trades != before.Trades+1 {
		t.Errorf("member trades %d -> %d", before.Trades, after.Trades)
	}
	eq(t, "member rebate", after.RebateUSD.Sub(before.RebateUSD), "9")
	if _, total, err := repo.ListTrades(ctx, Filter{TenantID: &s.tenant, Search: "An", Symbol: "GBPUSD", Limit: 10}); err != nil || total != 1 {
		t.Errorf("search by owner: %v total=%d", err, total)
	}
}

// An F2 changes branch and the F0 is replaced: past trades stay with the people who earned from them.
func TestPG_ReportsKeepTheTreeOfEachTrade(t *testing.T) {
	pool := open(t)
	ctx, now := context.Background(), time.Now().UTC()
	repo, tenant := New(pool), uuid.New()
	mustExec(t, pool, `INSERT INTO tenants (id, code, name) VALUES ($1, $2, 'n')`, tenant, "m"+tenant.String()[:12])
	oldF0 := member(t, pool, tenant, "F0", "Old", nil)
	x, y := member(t, pool, tenant, "F1", "X", &oldF0), member(t, pool, tenant, "F1", "Y", &oldF0)
	trader, account, deal := member(t, pool, tenant, "F2", "T", &x), uuid.New(), uuid.New()
	mustExec(t, pool, `INSERT INTO trading_accounts (id, tenant_id, tenant_user_id, account_number) VALUES ($1, $2, $3, '1')`, account, tenant, trader)
	mustExec(t, pool, `INSERT INTO commission_agreements (id, tenant_id, parent_tenant_user_id, child_tenant_user_id, rate, effective_from, created_by) VALUES ($1, $2, $3, $4, 70, $5, $3)`,
		deal, tenant, oldF0, x, now.AddDate(0, 0, -30))

	type slice struct {
		who    uuid.UUID
		role   string
		amount string
	}
	record := func(kind string, by uuid.UUID, lots, usd string, original, r1, f1 *uuid.UUID, slices ...slice) uuid.UUID {
		t.Helper()
		id := uuid.New()
		mustExec(t, pool, `INSERT INTO transactions (id, tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type, original_transaction_id, symbol, lots, close_time, rebate_amount, rebate_usd, status, f1_tenant_user_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, 'EURUSD', $8, $9, $10, $10, 'PROCESSED', $11)`, id, tenant, by, account, id.String(), kind, original, lots, now.Add(-time.Hour), usd, f1)
		for _, s := range slices {
			mustExec(t, pool, `INSERT INTO commission_transactions (tenant_id, transaction_id, beneficiary_tenant_user_id, role, r1_agreement_id, base_amount, commission_amount) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
				tenant, id, s.who, s.role, r1, usd, s.amount)
		}
		return id
	}
	first := record("TRADE", trader, "1", "100", nil, &deal, &x, slice{oldF0, "F0", "30"}, slice{x, "F1", "42"}, slice{trader, "F2", "28"})
	// R2 = 100%: the F1 earned nothing and has no slice
	record("TRADE", trader, "2", "10", nil, &deal, &x, slice{oldF0, "F0", "3"}, slice{trader, "F2", "7"})
	// A recall so small that only the F0's part survives rounding
	record("CLAWBACK", trader, "0", "-0.000001", &first, &deal, &x, slice{oldF0, "F0", "-0.000001"})
	record("TRADE", oldF0, "4", "8", nil, nil, nil, slice{oldF0, "F0", "8"})
	// Closed before the trader linked
	record("TRADE", trader, "8", "5", nil, nil, nil, slice{oldF0, "F0", "5"})

	mustExec(t, pool, `UPDATE tenant_users SET parent_tenant_user_id = $2 WHERE id = $1`, trader, y)
	record("TRADE", trader, "16", "50", nil, nil, &y, slice{oldF0, "F0", "20"}, slice{y, "F1", "30"})
	mustExec(t, pool, `UPDATE tenant_users SET role = 'F2' WHERE id = $1`, oldF0)
	newF0 := member(t, pool, tenant, "F0", "New", nil)
	mustExec(t, pool, `UPDATE tenant_users SET parent_tenant_user_id = $2 WHERE id = ANY($1)`, []uuid.UUID{x, y}, newF0)

	facts, err := repo.AnalyticsFacts(ctx, []uuid.UUID{tenant}, now.AddDate(0, 0, -7), now)
	if err != nil {
		t.Fatal(err)
	}
	commission, clawback, lots := map[string]decimal.Decimal{}, map[string]decimal.Decimal{}, map[string]decimal.Decimal{}
	for _, c := range facts.Commission {
		commission[c.Tier+" "+c.Agent] = commission[c.Tier+" "+c.Agent].Add(c.Commission)
		clawback[c.Tier+" "+c.Agent] = clawback[c.Tier+" "+c.Agent].Add(c.Clawback)
	}
	for _, f := range facts.Trades {
		lots[f.Tier+" "+f.Agent] = lots[f.Tier+" "+f.Agent].Add(f.Lots)
	}
	same := func(what string, got map[string]decimal.Decimal, want map[string]string) {
		t.Helper()
		if len(got) != len(want) {
			t.Errorf("%s = %v, want %v", what, got, want)
		}
		for key, amount := range want {
			eq(t, what+" "+key, got[key], amount)
		}
	}
	bx, by := x.String(), y.String()
	same("commission", commission, map[string]string{"F0 " + bx: "33", "F1 " + bx: "42", "F2 " + bx: "35", "F0 ": "13", "F0 " + by: "20", "F1 " + by: "30"})
	eq(t, "clawback in the old branch", clawback["F0 "+bx], "0.000001")
	same("lots", lots, map[string]string{"F2 " + bx: "3", "F0 ": "4", "F2 ": "8", "F2 " + by: "16"})

	agents, err := repo.ListAgents(ctx, []uuid.UUID{tenant}, now.AddDate(0, 0, -7), now)
	if err != nil || len(agents) != 2 {
		t.Fatalf("agents = %+v %v", agents, err)
	}
	for _, a := range agents {
		want := map[uuid.UUID][5]string{x: {"2", "3", "110", "42", "0"}, y: {"1", "16", "50", "30", "1"}}[a.TenantUserID]
		eq(t, a.Name+" trades", decimal.NewFromInt(a.Trades), want[0])
		eq(t, a.Name+" lots", a.Lots, want[1])
		eq(t, a.Name+" rebate", a.RebateUSD, want[2])
		eq(t, a.Name+" commission", a.CommissionUSD, want[3])
		eq(t, a.Name+" downline now", decimal.NewFromInt(a.Traders), want[4])
		if a.ActiveTraders != 1 {
			t.Errorf("%s active traders = %d", a.Name, a.ActiveTraders)
		}
	}
}
