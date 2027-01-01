//go:build pgintegration

// Runs against a database migrated with every file in migrations/:
//
//	ADMIN_PG_TEST_DSN=postgres://... go test -tags pgintegration ./internal/http/
package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/admin-svc/internal/repository"
)

type env struct {
	t     *testing.T
	pool  *pgxpool.Pool
	e     *echo.Echo
	keys  *jwttest.Pair
	mu    sync.Mutex
	now   time.Time
	super string
	h     *Handler
	// vaultUSDT is nil while the chain is unreadable.
	vaultUSDT *decimal.Decimal
}

func (v *env) vault(context.Context) (decimal.Decimal, error) {
	if v.vaultUSDT == nil {
		return decimal.Zero, errors.New("node down")
	}
	return *v.vaultUSDT, nil
}

func newEnv(t *testing.T) *env {
	dsn := os.Getenv("ADMIN_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("ADMIN_PG_TEST_DSN not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	v := &env{t: t, pool: pool, e: echo.New(), keys: jwttest.NewPair(t), now: time.Now()}
	h := NewHandler(repository.New(pool), logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{Level: "error", Stdout: true, Format: "console"})), v.vault, nil, SystemSource{})
	h.now = func() time.Time {
		v.mu.Lock()
		defer v.mu.Unlock()
		return v.now
	}
	v.e.Use(middleware.Context())
	v.h = h
	SetupRoutes(v.e, h, v.keys.Verifier, pool)
	v.super = v.admin("SUPER_ADMIN", false)
	return v
}

func (v *env) exec(sql string, args ...any) {
	v.t.Helper()
	if _, err := v.pool.Exec(context.Background(), sql, args...); err != nil {
		v.t.Fatalf("%v\n%s", err, sql)
	}
}

func (v *env) count(sql string, args ...any) int {
	v.t.Helper()
	var n int
	if err := v.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		v.t.Fatal(err)
	}
	return n
}

// at moves the server clock to a wall time in the report time zone.
func (v *env) at(s string) time.Time {
	loc, _ := time.LoadLocation(repository.ReportTimeZone)
	t, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
	if err != nil {
		v.t.Fatal(err)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.now = t
	return t
}

func (v *env) admin(role string, all bool, tenants ...uuid.UUID) string {
	v.t.Helper()
	id := uuid.New()
	v.exec(`INSERT INTO admins (id, email, password_hash, role, all_tenants, name) VALUES ($1, $2, 'x', $3, $4, 'Adm')`, id, id.String()+"@z.local", role, all)
	for _, t := range tenants {
		v.exec(`INSERT INTO admin_tenant_scopes (admin_id, tenant_id) VALUES ($1, $2)`, id, t)
	}
	tok, err := v.keys.Signer.GenerateAdminAccessToken(id.String(), role)
	if err != nil {
		v.t.Fatal(err)
	}
	return tok
}

type reply struct {
	code int
	raw  string
	data any
}

func (v *env) do(token, method, path string, body any) reply {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, "/api/v1/admin"+path, &buf)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", "pgtest")
	rec := httptest.NewRecorder()
	v.e.ServeHTTP(rec, req)
	var out struct {
		Data any `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return reply{rec.Code, rec.Body.String(), out.Data}
}

func (v *env) want(code int, token, method, path string, body any) reply {
	v.t.Helper()
	r := v.do(token, method, path, body)
	if r.code != code {
		v.t.Fatalf("%s %s = %d, want %d: %s", method, path, r.code, code, r.raw)
	}
	return r
}

type obj = map[string]any

func (r reply) obj() obj    { o, _ := r.data.(obj); return o }
func (r reply) list() []any { l, _ := r.data.([]any); return l }

// find returns the object whose key equals val.
func find(list any, key, val string) obj {
	l, _ := list.([]any)
	for _, x := range l {
		if o, ok := x.(obj); ok && o[key] == val {
			return o
		}
	}
	return nil
}

func (v *env) money(what string, got any, want string) {
	v.t.Helper()
	s, ok := got.(string)
	if !ok || !decimal.RequireFromString(s).Equal(decimal.RequireFromString(want)) {
		v.t.Errorf("%s = %v, want %s", what, got, want)
	}
}

type tenant struct {
	id, member, account uuid.UUID
	code                string
}

func (v *env) tenant() tenant {
	v.t.Helper()
	n := tenant{id: uuid.New(), member: uuid.New(), account: uuid.New()}
	n.code = "h" + n.id.String()[:12]
	v.exec(`INSERT INTO tenants (id, code, name) VALUES ($1, $2, $2)`, n.id, n.code)
	var uid int64
	if err := v.pool.QueryRow(context.Background(), `INSERT INTO users (name, email) VALUES ($1, $2) RETURNING id`, "U"+n.code, n.code+"@z.local").Scan(&uid); err != nil {
		v.t.Fatal(err)
	}
	v.exec(`INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role) VALUES ($1, $2, $3, $4, 'F1')`, n.member, n.id, uid, n.code)
	v.exec(`INSERT INTO trading_accounts (id, tenant_id, tenant_user_id, account_number) VALUES ($1, $2, $3, $4)`, n.account, n.id, n.member, "A"+n.code)
	return n
}

func (v *env) trade(n tenant, kind, usd string, closed time.Time) {
	v.t.Helper()
	id := uuid.New()
	v.exec(`INSERT INTO transactions (id, tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type, symbol, lots, close_time,
		rebate_amount, rebate_usd, status, received_at) VALUES ($1, $2, $3, $4, $5, $6, 'EURUSD', 1, $7, $8, $8, 'PROCESSED', $7)`,
		id, n.id, n.member, n.account, id.String(), kind, closed, usd)
}

func (v *env) plan(price, pct string) string {
	v.t.Helper()
	r := v.want(201, v.super, "POST", "/plans", obj{"tier": "GROWTH", "name": "Test " + price, "monthly_price_usd": price, "revenue_share_pct": pct,
		"limits": obj{"members": 10}, "features": []string{"WEBHOOKS"}})
	return r.obj()["id"].(string)
}

func (v *env) subscribe(n tenant, body obj) obj {
	v.t.Helper()
	return v.want(200, v.super, "PUT", "/subscriptions/"+n.id.String(), body).obj()
}

func (v *env) generate(month string, n tenant) obj {
	v.t.Helper()
	return find(v.want(200, v.super, "POST", "/invoices/generate", obj{"month": month}).obj()["created"], "tenant_id", n.id.String())
}

func (v *env) someAdmin() (id uuid.UUID) {
	v.t.Helper()
	if err := v.pool.QueryRow(context.Background(), `SELECT id FROM admins LIMIT 1`).Scan(&id); err != nil {
		v.t.Fatal(err)
	}
	return id
}

// fill gives n at least one row in everything the admin API lists.
func (v *env) fill(n tenant, plan string, now time.Time) {
	v.t.Helper()
	v.exec(`UPDATE tenant_users SET created_at = $2 WHERE tenant_id = $1`, n.id, now.Add(-time.Hour))
	v.exec(`INSERT INTO trading_accounts (tenant_id, account_number) VALUES ($1, $2)`, n.id, "FREE"+n.code)
	v.exec(`INSERT INTO broker_statements (tenant_id, statement_date, source, status) VALUES ($1, $2::date, 'PULL', 'PROCESSED')`, n.id, now.AddDate(0, 0, -2).Format(time.DateOnly))
	wallet, uw := uuid.New(), uuid.New()
	v.exec(`INSERT INTO wallet_accounts (id, tenant_id, tenant_user_id, status, frozen_reason) VALUES ($1, $2, $3, 'FROZEN', 'kyc')`, wallet, n.id, n.member)
	v.exec(`INSERT INTO user_wallets (id, tenant_id, tenant_user_id, wallet_address) VALUES ($1, $2, $3, '0x3996d1e25b279a7e48e2fa831813a61866c66eb7')`, uw, n.id, n.member)
	v.exec(`INSERT INTO withdrawals (tenant_id, tenant_user_id, wallet_account_id, user_wallet_id, amount, receive_amount, wallet_address, status, idempotency_key, requested_at, source)
		VALUES ($1, $2, $3, $4, 150, 149.8, '0x3996d1e25b279a7e48e2fa831813a61866c66eb7', 'PENDING_APPROVAL', $5, $6, 'AUTO')`, n.id, n.member, wallet, uw, n.code, now.Add(-time.Hour))
	tx := uuid.New()
	v.exec(`INSERT INTO transactions (id, tenant_id, tenant_user_id, trading_account_id, external_transaction_id, symbol, lots, close_time, rebate_amount, rebate_usd, status, received_at)
		VALUES ($1, $2, $3, $4, 'T', 'EURUSD', 1, $5, 7, 7, 'PROCESSED', $5)`, tx, n.id, n.member, n.account, now.Add(-2*time.Minute))
	v.exec(`INSERT INTO commission_transactions (tenant_id, transaction_id, beneficiary_tenant_user_id, role, base_amount, commission_amount) VALUES ($1, $2, $3, 'F1', 7, 7)`, n.id, tx, n.member)
	v.subscribe(n, obj{"plan_id": plan, "cycle": "MONTHLY"})
	v.exec(`INSERT INTO invoices (number, tenant_id, period_start, period_end, total_usd) VALUES ($1, $2, '2020-01-01', '2020-02-01', 5)`, "X-"+n.code, n.id)
	v.want(200, v.super, "PUT", "/feature-flags/ai_cashflow/overrides/"+n.id.String(), obj{"enabled": false})
	v.exec(`INSERT INTO payout_transactions (withdrawal_id, tenant_id, tenant_user_id, to_address, amount, fee, receive_amount, tx_hash, status, broadcast_at, updated_at, queued_since, next_attempt_at, queue_reason)
		SELECT id, tenant_id, tenant_user_id, wallet_address, amount, fee, receive_amount, '', 'QUEUED', $2, $2, $2, $2, 'VAULT_FUNDS' FROM withdrawals WHERE tenant_id = $1`, n.id, now)
	sent, settlement, by := uuid.New(), uuid.New(), v.someAdmin()
	v.exec(`INSERT INTO invoices (id, number, tenant_id, period_start, period_end, total_usd, status, issued_at, due_at) VALUES ($1, $2, $3, '2020-02-01', '2020-03-01', 5, 'SENT', $4, $4::timestamptz + INTERVAL '1 day')`, sent, "S-"+n.code, n.id, now)
	v.exec(`INSERT INTO invoice_payments (invoice_id, amount_usd, method, reference, paid_at, recorded_by) VALUES ($1, 1, 'CARD', 'p', $2, $3)`, sent, now, by)
	v.exec(`INSERT INTO broker_settlements (id, tenant_id, cutoff, created_by) VALUES ($1, $2, $3, $4)`, settlement, n.id, now, by)
	v.deposit(n.id, "9", now)
	v.exec(`INSERT INTO broker_settlement_payments (settlement_id, tenant_id, amount_usd, reference, paid_at, recorded_by) VALUES ($1, $2, 1, $3, $4, $5)`, settlement, n.id, "REF-"+n.code, now, by)
	v.exec(`INSERT INTO ingest_failures (tenant_id, source, kind, ref, payload, reason) VALUES ($1, 'WALLET', 'TRADE', $2, '{"secret":"payload"}', 'no F0')`, n.id, "IF-"+n.code)
}

func lineOf(inv obj, kind string) obj { return find(inv["lines"], "kind", kind) }

func TestPG_ScopeOnEveryEndpoint(t *testing.T) {
	v := newEnv(t)
	mine, other := v.tenant(), v.tenant()
	now := time.Now()
	plan := v.plan("10", "5")
	for _, n := range []tenant{mine, other} {
		v.fill(n, plan, now)
	}
	op, all, none := v.admin("OPERATOR", false, mine.id), v.admin("OPERATOR", true), v.admin("OPERATOR", false)
	lists := []string{"/tenants", "/members?page_size=500", "/trading-accounts/unowned?page_size=500", "/trades?page_size=500", "/withdrawals?page_size=500",
		"/statements?page_size=500", "/statements?latest=true&page_size=500", "/analytics", "/agents", "/audit-logs?page_size=500", "/subscriptions", "/usage",
		"/invoices?page_size=500", "/feature-flags", "/settlements?page_size=500", "/receivables", "/reconciliation", "/ingest-failures?page_size=500", "/notices",
		"/settlement-automation", "/deposits?page_size=500"}
	for _, path := range lists {
		r := v.want(200, op, "GET", path, nil)
		if !strings.Contains(r.raw, mine.code) && !strings.Contains(r.raw, mine.id.String()) {
			t.Errorf("%s hides the operator's own tenant: %.300s", path, r.raw)
		}
		for _, leak := range []string{other.code, other.id.String(), other.member.String()} {
			if strings.Contains(r.raw, leak) {
				t.Errorf("%s leaks %s", path, leak)
			}
		}
		// Paged lists are narrowed to the tenant, a reused database can hold more rows than one page
		wide := path
		if strings.Contains(path, "page_size") {
			wide += "&tenant_id=" + other.id.String()
		}
		if r := v.want(200, all, "GET", wide, nil); !strings.Contains(r.raw, other.code) && !strings.Contains(r.raw, other.id.String()) {
			t.Errorf("%s hides a tenant from an all_tenants operator", path)
		}
		if r := v.want(200, none, "GET", path, nil); strings.Contains(r.raw, mine.code) || strings.Contains(r.raw, mine.id.String()) {
			t.Errorf("%s shows a tenant to an operator without scope", path)
		}
		if path != "/feature-flags" {
			sep := "?"
			if strings.Contains(path, "?") {
				sep = "&"
			}
			v.want(403, op, "GET", path+sep+"tenant_id="+other.id.String(), nil)
			v.want(200, op, "GET", path+sep+"tenant_id="+mine.id.String(), nil)
		}
	}

	// Every nested array of /analytics holds only the caller's tenant
	facts := v.want(200, op, "GET", "/analytics", nil).obj()
	for name, key := range map[string]string{"tenants": "code", "agents": "tenant", "commission": "t", "trades": "t", "new_members": "t", "member_totals": "t", "withdrawals": "t", "statements": "t"} {
		rows := facts[name].([]any)
		if len(rows) == 0 {
			t.Errorf("analytics.%s is empty, the check proves nothing", name)
		}
		for _, x := range rows {
			if x.(obj)[key] != mine.code {
				t.Errorf("analytics.%s leaks %v", name, x)
			}
		}
	}
	// Totals must be scoped in SQL, not after paging
	sum := v.want(200, op, "GET", "/withdrawals/summary", nil).list()
	if len(sum) != 1 || sum[0].(obj)["count"] != 1.0 || sum[0].(obj)["status"] != "PENDING_APPROVAL" {
		t.Errorf("summary = %v", sum)
	}
	v.want(403, op, "GET", "/withdrawals/summary?tenant_id="+other.id.String(), nil)
	if act := v.want(200, op, "GET", "/activity", nil).obj(); act["trades"] != 1.0 || act["active_accounts"] != 1.0 {
		t.Errorf("activity trades = %v accounts = %v, want 1 1", act["trades"], act["active_accounts"])
	}
	perMinute := 0.0
	for _, b := range v.want(200, op, "GET", "/activity", nil).obj()["buckets"].([]any) {
		perMinute += b.(obj)["trades"].(float64)
	}
	if perMinute != 1 {
		t.Errorf("activity buckets sum to %v, want 1", perMinute)
	}
	v.want(403, op, "GET", "/activity?tenant_id="+other.id.String(), nil)
	if r := v.want(200, op, "GET", "/trades?page_size=1", nil); !strings.Contains(r.raw, `"total_items":1`) {
		t.Errorf("trades pagination counts other tenants: %.200s", r.raw)
	}
	if p := find(v.want(200, op, "GET", "/plans", nil).data, "id", plan); p == nil || p["tenant_count"] != 1.0 {
		t.Errorf("plan for operator = %v, want tenant_count 1", p)
	}

	// Single resources
	v.want(200, op, "GET", "/tenants/"+mine.id.String(), nil)
	v.want(403, op, "GET", "/tenants/"+other.id.String(), nil)
	inv := find(v.want(200, v.super, "GET", "/invoices?tenant_id="+other.id.String(), nil).data, "tenant_id", other.id.String())["id"].(string)
	v.want(403, op, "GET", "/invoices/"+inv, nil)
	v.want(200, v.super, "GET", "/invoices/"+inv, nil)

	// Platform audit rows (no tenant) are for super admins only
	if r := v.want(200, all, "GET", "/audit-logs?page_size=500", nil); strings.Contains(r.raw, plan) && find(r.data, "target_id", plan) != nil {
		t.Error("operator sees a platform audit entry")
	}
	if r := v.want(200, v.super, "GET", "/audit-logs?page_size=500&category=billing&from="+now.Add(-time.Minute).UTC().Format(time.RFC3339), nil); find(r.data, "target_id", plan) == nil {
		t.Error("super admin misses the plan audit entry")
	}

	// New fields for approval and freeze
	tn := v.want(200, op, "GET", "/tenants/"+mine.id.String(), nil).obj()
	if tn["withdrawals_pending_approval"] != 1.0 || tn["withdrawals_in_review"] != 0.0 {
		t.Errorf("tenant counts = %v %v", tn["withdrawals_pending_approval"], tn["withdrawals_in_review"])
	}
	wd := v.want(200, op, "GET", "/withdrawals?status=pending_approval", nil).list()
	if len(wd) != 1 || wd[0].(obj)["source"] != "AUTO" || wd[0].(obj)["approved_by"] != nil {
		t.Errorf("withdrawals = %v", wd)
	}
	m := v.want(200, op, "GET", "/members", nil).list()
	if len(m) != 1 || m[0].(obj)["wallet_status"] != "FROZEN" || m[0].(obj)["frozen_reason"] != "kyc" {
		t.Errorf("members = %v", m)
	}

	// Super-admin-only routes stay closed even for an all_tenants operator
	id := mine.id.String()
	for _, x := range [][2]string{{"POST", "/plans"}, {"PATCH", "/plans/" + plan}, {"DELETE", "/plans/" + plan}, {"PUT", "/subscriptions/" + id},
		{"DELETE", "/subscriptions/" + id}, {"GET", "/billing/overview"}, {"POST", "/invoices/generate"}, {"POST", "/invoices/" + inv + "/send"},
		{"POST", "/invoices/" + inv + "/void"}, {"POST", "/invoices/" + inv + "/payments"}, {"PATCH", "/feature-flags/withdrawals"},
		{"PUT", "/feature-flags/withdrawals/overrides/" + id}, {"DELETE", "/feature-flags/withdrawals/overrides/" + id}} {
		v.want(403, all, x[0], x[1], obj{})
	}
	// Losing the role or being disabled takes effect on the next request
	v.exec(`UPDATE admins SET status = 'DISABLED' WHERE id IN (SELECT admin_id FROM admin_tenant_scopes WHERE tenant_id = $1)`, mine.id)
	v.want(401, op, "GET", "/tenants", nil)
	v.want(403, v.keys.UserToken(t), "GET", "/plans", nil)
}

func TestPG_InvoiceMonthBoundariesAndHistory(t *testing.T) {
	v := newEnv(t)
	n := v.tenant()
	started := v.at("2024-10-15 09:00")
	plan := v.plan("490", "3")
	v.subscribe(n, obj{"plan_id": plan, "cycle": "MONTHLY"})

	loc := started.Location()
	nov := time.Date(2024, 11, 1, 0, 0, 0, 0, loc)
	dec := nov.AddDate(0, 1, 0)
	v.trade(n, "TRADE", "1000", started.Add(-time.Second)) // before the subscription
	v.trade(n, "TRADE", "11", nov.Add(-time.Microsecond))  // last instant of October
	v.trade(n, "TRADE", "100.10", nov)                     // first instant of November, still October in UTC
	v.trade(n, "CLAWBACK", "-10", nov.AddDate(0, 0, 3))
	v.trade(n, "TRADE", "50", dec.Add(-time.Microsecond))
	v.trade(n, "TRADE", "777", dec)

	v.at("2024-11-30 23:59")
	v.want(422, v.super, "POST", "/invoices/generate", obj{"month": "2024-11"})
	v.want(400, v.super, "POST", "/invoices/generate", obj{"month": "2024-13"})
	v.at("2024-12-01 00:00")
	oct, inv := v.generate("2024-10", n), v.generate("2024-11", n)
	v.money("October total", oct["total_usd"], "490.33")
	v.money("November base", lineOf(inv, "REVENUE_SHARE")["base_usd"], "140.10")
	v.money("November share", lineOf(inv, "REVENUE_SHARE")["amount_usd"], "4.20")
	v.money("November fee", lineOf(inv, "PLAN_FEE")["amount_usd"], "490")
	v.money("November total", inv["total_usd"], "494.20")
	if inv["status"] != "DRAFT" || inv["number"] == oct["number"] || v.generate("2024-11", n) != nil {
		t.Fatalf("invoice = %v", inv)
	}
	octMRR := func() obj {
		return find(v.want(200, v.super, "GET", "/billing/overview?months=6", nil).obj()["segments"], "tenant_id", n.id.String())
	}
	v.money("MRR before", octMRR()["monthly_usd"], "490")

	// A new price must leave issued invoices, past MRR and past months alone
	v.at("2024-12-10 00:00")
	v.want(200, v.super, "PATCH", "/plans/"+plan, obj{"monthly_price_usd": "990", "revenue_share_pct": "10"})
	v.trade(n, "TRADE", "100", v.at("2024-12-20 00:00"))
	v.at("2025-02-01 00:00")
	id := inv["id"].(string)
	if got := v.want(200, v.super, "GET", "/invoices/"+id, nil); got.obj()["total_usd"] != inv["total_usd"] {
		t.Errorf("issued invoice changed: %v", got.obj()["total_usd"])
	}
	segs := v.want(200, v.super, "GET", "/billing/overview?months=6", nil).obj()
	var prices []string
	for _, s := range segs["segments"].([]any) {
		if s.(obj)["tenant_id"] == n.id.String() {
			prices = append(prices, s.(obj)["monthly_usd"].(string))
		}
	}
	if fmt.Sprint(prices) != "[490 990]" {
		t.Errorf("MRR segments = %v, want [490 990]", prices)
	}
	decInv := v.generate("2024-12", n)
	// The 15 December period starts after the change, so it carries the new price; 777 at 3%, 100 at 10%
	v.money("December fee", lineOf(decInv, "PLAN_FEE")["amount_usd"], "990")
	v.money("December total", decInv["total_usd"], "1023.31")
	if c := v.count(`SELECT COUNT(*) FROM subscriptions WHERE tenant_id = $1 AND plan_id <> $2`, n.id, plan); c != 0 {
		t.Errorf("%d rows lost the plan the tenant chose", c)
	}

	// A clawback that lands after invoicing shows up in the check and leaves the invoice alone
	check := func() obj {
		got := v.want(200, v.super, "GET", "/invoices/"+id, nil).obj()
		v.money("frozen total", got["total_usd"], "494.20")
		return got["revenue_share_check"].(obj)
	}
	// Another paying tenant's trades in the same month must stay out of this tenant's check
	neighbour := v.tenant()
	clock := v.now
	v.at("2024-10-01 00:00")
	v.subscribe(neighbour, obj{"plan_id": v.plan("1", "5"), "cycle": "MONTHLY"})
	v.trade(neighbour, "TRADE", "5000", nov.AddDate(0, 0, 1))
	v.at(clock.Format("2006-01-02 15:04"))
	if c := check(); c["mismatch"] != false {
		t.Errorf("check on unchanged data = %v", c)
	}
	v.trade(n, "CLAWBACK", "-40.10", nov.AddDate(0, 0, 5))
	c := check()
	v.money("billed base", c["billed_base_usd"], "140.10")
	v.money("current base", c["current_base_usd"], "100")
	v.money("billed amount", c["billed_amount_usd"], "4.20")
	v.money("current amount", c["current_amount_usd"], "3")
	if c["mismatch"] != true {
		t.Error("late clawback not flagged")
	}
	if l := v.want(200, v.super, "GET", "/invoices?page_size=1", nil).list(); l[0].(obj)["revenue_share_check"] != nil {
		t.Error("the list must not carry the check")
	}
	// Voiding frees the month, and the old month still uses the old terms
	v.want(200, v.super, "POST", "/invoices/"+id+"/void", nil)
	again := v.generate("2024-11", n)
	v.money("regenerated November", again["total_usd"], "493")
	if again["number"] == inv["number"] {
		t.Error("invoice number reused")
	}
	// Canceling later still bills the months before it
	v.want(200, v.super, "DELETE", "/subscriptions/"+n.id.String(), nil)
	v.want(404, v.super, "DELETE", "/subscriptions/"+n.id.String(), nil)
	v.money("January after cancel", v.generate("2025-01", n)["total_usd"], "990")
	if s := find(v.want(200, v.super, "GET", "/subscriptions", nil).data, "tenant_id", n.id.String()); s["status"] != "CANCELED" {
		t.Errorf("subscription = %v", s)
	}
}

func TestPG_YearlyTrialAndCustomPrice(t *testing.T) {
	v := newEnv(t)
	yearly, trial, free := v.tenant(), v.tenant(), v.tenant()
	v.at("2023-03-10 08:00")
	plan, zero := v.plan("490", "2"), v.plan("0", "0")
	v.subscribe(yearly, obj{"plan_id": plan, "cycle": "YEARLY", "custom_price_usd": "400.50"})
	s := v.subscribe(trial, obj{"plan_id": plan, "cycle": "MONTHLY", "trial_ends_at": "2023-04-20"})
	v.subscribe(free, obj{"plan_id": zero, "cycle": "MONTHLY"})
	if s["status"] != "TRIALING" {
		t.Errorf("trial = %v", s)
	}
	v.trade(trial, "TRADE", "1000", v.at("2023-03-15 00:00"))
	v.trade(yearly, "TRADE", "1000", v.at("2023-04-15 00:00"))
	v.trade(yearly, "CLAWBACK", "-2000", v.at("2023-05-15 00:00"))
	v.at("2023-06-01 00:00")
	r := v.want(200, v.super, "POST", "/invoices/generate", obj{"month": "2023-03"}).obj()
	v.money("yearly fee", find(r["created"], "tenant_id", yearly.id.String())["total_usd"], "4806")
	if find(r["created"], "tenant_id", trial.id.String()) != nil || find(r["skipped"], "tenant_id", trial.id.String()) != nil {
		t.Error("trial month was billed")
	}
	if find(r["skipped"], "tenant_id", free.id.String()) == nil {
		t.Error("zero-price tenant not reported as skipped")
	}
	r = v.want(200, v.super, "POST", "/invoices/generate", obj{"month": "2023-04"}).obj()
	v.money("yearly tenant, later month", find(r["created"], "tenant_id", yearly.id.String())["total_usd"], "20")
	v.money("first month after trial", find(r["created"], "tenant_id", trial.id.String())["total_usd"], "490")
	if v.generate("2023-05", yearly) != nil {
		t.Error("net negative month produced an invoice")
	}
	s = find(v.want(200, v.super, "GET", "/subscriptions", nil).data, "tenant_id", trial.id.String())
	if s["status"] != "ACTIVE" || !strings.HasPrefix(s["current_period_start"].(string), "2023-05-20") {
		t.Errorf("rolled subscription = %v", s)
	}
	v.want(422, v.super, "PUT", "/subscriptions/"+trial.id.String(), obj{"plan_id": uuid.NewString(), "cycle": "MONTHLY"})
	v.want(422, v.super, "PUT", "/subscriptions/"+trial.id.String(), obj{"plan_id": plan, "cycle": "WEEKLY"})
	v.want(404, v.super, "PUT", "/subscriptions/"+uuid.NewString(), obj{"plan_id": plan, "cycle": "MONTHLY"})
}

func TestPG_PaymentsAndStatus(t *testing.T) {
	v := newEnv(t)
	n := v.tenant()
	v.at("2022-05-05 00:00")
	v.subscribe(n, obj{"plan_id": v.plan("100", "0"), "cycle": "MONTHLY"})
	v.at("2022-06-01 00:00")
	inv := v.generate("2022-05", n)["id"].(string)
	pay := func(amount, ref string) obj {
		return obj{"amount_usd": amount, "method": "BANK_TRANSFER", "reference": ref, "paid_at": "2022-06-01"}
	}
	path := "/invoices/" + inv
	v.want(409, v.super, "POST", path+"/payments", pay("10", "draft"))
	sent := v.want(200, v.super, "POST", path+"/send", nil).obj()
	if sent["status"] != "SENT" || !strings.HasPrefix(sent["due_at"].(string), "2022-06-1") {
		t.Errorf("sent = %v", sent)
	}
	v.want(409, v.super, "POST", path+"/send", nil)
	for _, bad := range []string{"100.01", "0", "-5", "1.001"} {
		v.want(422, v.super, "POST", path+"/payments", pay(bad, "bad"))
	}
	future := pay("1", "f")
	future["paid_at"] = "2022-06-03"
	v.want(422, v.super, "POST", path+"/payments", future)

	v.at("2022-06-20 00:00")
	overdue := v.want(200, v.super, "GET", "/invoices?status=OVERDUE&tenant_id="+n.id.String(), nil).list()
	if len(overdue) != 1 || len(v.want(200, v.super, "GET", "/invoices?status=SENT&tenant_id="+n.id.String(), nil).list()) != 0 {
		t.Errorf("overdue = %v", overdue)
	}
	if s := find(v.want(200, v.super, "GET", "/subscriptions", nil).data, "tenant_id", n.id.String()); s["status"] != "PAST_DUE" {
		t.Errorf("subscription = %v", s["status"])
	}

	// Ten payments of 30 race for 100 outstanding: exactly three fit
	codes := make([]int, 10)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i] = v.do(v.super, "POST", path+"/payments", pay("30", fmt.Sprintf("R%d", i))).code
		}()
	}
	wg.Wait()
	ok := 0
	for _, c := range codes {
		if c == 201 {
			ok++
		} else if c != 422 {
			t.Errorf("racing payment = %d", c)
		}
	}
	got := v.want(200, v.super, "GET", path, nil).obj()
	if ok != 3 || len(got["payments"].([]any)) != 3 {
		t.Fatalf("accepted %d payments, want 3", ok)
	}
	v.money("outstanding", got["outstanding_usd"], "10")
	ref := got["payments"].([]any)[0].(obj)["reference"].(string)
	v.want(409, v.super, "POST", path+"/payments", pay("1", ref))
	v.want(409, v.super, "POST", path+"/void", nil)
	if done := v.want(201, v.super, "POST", path+"/payments", pay("10", "last")).obj(); done["status"] != "PAID" {
		t.Errorf("status = %v, want PAID", done["status"])
	}
	v.want(409, v.super, "POST", path+"/payments", pay("1", "extra"))
	if n := v.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE target_id = $1 AND action = 'invoice.payment'`, inv); n != 4 {
		t.Errorf("payment audit rows = %d, want 4", n)
	}
	v.at("2022-07-01 00:00")
	void := v.generate("2022-06", n)["id"].(string)
	v.want(200, v.super, "POST", "/invoices/"+void+"/void", nil)
	v.want(409, v.super, "POST", "/invoices/"+void+"/payments", pay("1", "void"))
	v.want(409, v.super, "POST", "/invoices/"+void+"/send", nil)
}

func TestPG_PaymentRacesVoid(t *testing.T) {
	v := newEnv(t)
	plan := v.plan("100", "0")
	v.at("2019-05-05 00:00")
	var tenants []tenant
	for range 20 {
		n := v.tenant()
		v.subscribe(n, obj{"plan_id": plan, "cycle": "MONTHLY"})
		tenants = append(tenants, n)
	}
	v.at("2019-06-01 00:00")
	created := v.want(200, v.super, "POST", "/invoices/generate", obj{"month": "2019-05"}).obj()["created"]
	var wg sync.WaitGroup
	for _, n := range tenants {
		path := "/invoices/" + find(created, "tenant_id", n.id.String())["id"].(string)
		v.want(200, v.super, "POST", path+"/send", nil)
		var pay, void int
		wg.Add(2)
		go func() {
			defer wg.Done()
			pay = v.do(v.super, "POST", path+"/payments", obj{"amount_usd": "40", "method": "CARD", "reference": "r", "paid_at": "2019-06-01"}).code
		}()
		go func() { defer wg.Done(); void = v.do(v.super, "POST", path+"/void", nil).code }()
		wg.Wait()
		if (pay != 201 || void != 409) && (pay != 409 || void != 200) {
			t.Errorf("payment = %d, void = %d", pay, void)
		}
		if c := v.count(`SELECT COUNT(*) FROM invoices i JOIN invoice_payments p ON p.invoice_id = i.id WHERE i.tenant_id = $1 AND i.status = 'VOID'`, n.id); c != 0 {
			t.Error("a void invoice holds a payment")
		}
	}
}

func TestPG_ConcurrentGenerateAndPlanDelete(t *testing.T) {
	v := newEnv(t)
	v.at("2021-02-05 00:00")
	plan := v.plan("100", "0")
	var tenants []tenant
	for range 5 {
		n := v.tenant()
		v.subscribe(n, obj{"plan_id": plan, "cycle": "MONTHLY"})
		tenants = append(tenants, n)
	}
	v.at("2021-03-01 00:00")
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r := v.do(v.super, "POST", "/invoices/generate", obj{"month": "2021-02"}); r.code != 200 {
				t.Errorf("generate = %d %s", r.code, r.raw)
			}
		}()
	}
	wg.Wait()
	for _, n := range tenants {
		if c := v.count(`SELECT COUNT(*) FROM invoices WHERE tenant_id = $1`, n.id); c != 1 {
			t.Errorf("tenant has %d invoices, want 1", c)
		}
	}
	v.want(409, v.super, "DELETE", "/plans/"+plan, nil)

	// Archiving races with subscribing: an archived plan never ends up with a live subscription
	for range 15 {
		p, n := v.plan("1", "0"), v.tenant()
		var del, put int
		wg.Add(2)
		go func() { defer wg.Done(); del = v.do(v.super, "DELETE", "/plans/"+p, nil).code }()
		go func() {
			defer wg.Done()
			put = v.do(v.super, "PUT", "/subscriptions/"+n.id.String(), obj{"plan_id": p, "cycle": "MONTHLY"}).code
		}()
		wg.Wait()
		if (del != 200 || put != 422) && (del != 409 || put != 200) {
			t.Errorf("delete = %d, subscribe = %d", del, put)
		}
	}
	if c := v.count(`SELECT COUNT(*) FROM subscriptions s JOIN plans p ON p.id = s.plan_id WHERE s.ended_at IS NULL AND p.archived_at IS NOT NULL`); c != 0 {
		t.Errorf("%d live subscriptions on archived plans", c)
	}

	// Racing changes for one tenant leave exactly one live row and no overlap
	n := v.tenant()
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r := v.do(v.super, "PUT", "/subscriptions/"+n.id.String(), obj{"plan_id": plan, "cycle": "MONTHLY", "custom_price_usd": fmt.Sprint(i + 1)}); r.code != 200 {
				t.Errorf("subscribe = %d %s", r.code, r.raw)
			}
		}()
	}
	wg.Wait()
	if c := v.count(`SELECT COUNT(*) FROM subscriptions WHERE tenant_id = $1 AND ended_at IS NULL`, n.id); c != 1 {
		t.Errorf("live rows = %d, want 1", c)
	}
}

func TestPG_FlagsUsageAndAudit(t *testing.T) {
	v := newEnv(t)
	n := v.tenant()
	key, over := "/feature-flags/statement_auto_pull", "/overrides/"+n.id.String()
	audits := func() int {
		return v.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE category = 'FLAG' AND tenant_id = $1 AND user_agent = 'pgtest' AND ip_address <> ''`, n.id)
	}
	f := v.want(200, v.super, "PUT", key+over, obj{"enabled": false}).obj()
	if o := find(f["overrides"], "tenant_id", n.id.String()); o == nil || o["enabled"] != false || f["updated_by"] == nil {
		t.Errorf("flag = %v", f)
	}
	v.want(200, v.super, "PUT", key+over, obj{"enabled": false}) // unchanged, no second entry
	if audits() != 1 {
		t.Errorf("audit rows = %d, want 1", audits())
	}
	v.want(200, v.super, "DELETE", key+over, nil)
	v.want(200, v.super, "DELETE", key+over, nil)
	if audits() != 2 {
		t.Errorf("audit rows = %d, want 2", audits())
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r := v.do(v.super, "PUT", key+over, obj{"enabled": false}); r.code != 200 {
				t.Errorf("override = %d %s", r.code, r.raw)
			}
		}()
	}
	wg.Wait()
	if audits() != 3 {
		t.Errorf("audit rows after ten equal writes at once = %d, want 3", audits())
	}
	v.want(200, v.super, "DELETE", key+over, nil)
	v.want(404, v.super, "PATCH", "/feature-flags/nope", obj{"enabled": true})
	v.want(404, v.super, "PUT", key+"/overrides/"+uuid.NewString(), obj{"enabled": true})
	v.want(400, v.super, "PATCH", key, obj{})
	if f := v.want(200, v.super, "PATCH", key, obj{"enabled": false}).obj(); f["enabled"] != false {
		t.Errorf("flag = %v", f)
	}
	v.want(200, v.super, "PATCH", key, obj{"enabled": true})

	// Usage counts one calendar month in the report time zone
	loc := v.at("2020-08-15 00:00").Location()
	aug := time.Date(2020, 8, 1, 0, 0, 0, 0, loc)
	v.exec(`UPDATE tenant_users SET created_at = $2 WHERE tenant_id = $1`, n.id, aug.AddDate(0, 1, 0))
	v.trade(n, "TRADE", "1", aug.Add(-time.Microsecond))
	v.trade(n, "TRADE", "1", aug)
	v.trade(n, "CLAWBACK", "-1", aug)
	v.admin("OPERATOR", false, n.id)
	usage := func(month string) obj {
		return find(v.want(200, v.super, "GET", "/usage?month="+month, nil).data, "tenant_id", n.id.String())
	}
	u := usage("2020-08")
	if u["trades"] != 1.0 || u["members"] != 0.0 || u["operators"].(float64) < 1 || u["limits"] != nil {
		t.Errorf("usage = %v", u)
	}
	v.subscribe(n, obj{"plan_id": v.plan("1", "0"), "cycle": "MONTHLY"})
	if u := usage("2020-08"); u["limits"].(obj)["members"] != 10.0 || u["limits"].(obj)["trades"] != nil {
		t.Errorf("limits = %v", u["limits"])
	}
	if u := usage("2020-07"); u["limits"] != nil || u["trades"] != 1.0 {
		t.Errorf("July usage = %v", u)
	}
	v.want(400, v.super, "GET", "/usage?month=2020-09", nil)
	v.want(400, v.super, "GET", "/audit-logs?admin_id=x", nil)
}

func TestPG_WriteRollsBackWhenAuditFails(t *testing.T) {
	v := newEnv(t)
	name := "ghost-" + uuid.NewString()
	// An unknown admin breaks the audit foreign key after the plan row is written
	_, err := repository.New(v.pool).CreatePlan(context.Background(), uuid.New(), repository.PlanInput{Tier: "STARTER", Name: name,
		Limits: repository.Limits{}, Features: []string{}})
	if err == nil {
		t.Fatal("create without a valid audit entry succeeded")
	}
	if c := v.count(`SELECT COUNT(*) FROM plans WHERE name = $1`, name); c != 0 {
		t.Error("plan was kept without an audit entry")
	}
}

// The same three people belong to every tenant; each tenant sees only the names its own provider gave.
func TestPG_MemberNamesStayInTheirTenant(t *testing.T) {
	v := newEnv(t)
	run := uuid.NewString()[:8]
	roles := []string{"F0", "F1", "F2"}
	users := map[string]int64{}
	for _, role := range roles {
		var id int64
		if err := v.pool.QueryRow(context.Background(), `INSERT INTO users (name, email) VALUES ($1, $2) RETURNING id`,
			"Shared "+run+role, run+role+"@z.local").Scan(&id); err != nil {
			t.Fatal(err)
		}
		users[role] = id
	}
	type side struct {
		id    uuid.UUID
		names map[string]string
	}
	now := time.Now()
	seed := func(tag string, display func(role string) any) side {
		s := side{id: uuid.New(), names: map[string]string{}}
		v.exec(`INSERT INTO tenants (id, code, name) VALUES ($1, $2, 'n')`, s.id, "n"+s.id.String()[:12])
		ids := map[string]uuid.UUID{}
		var parent *uuid.UUID
		for _, role := range roles {
			id, ext := uuid.New(), "ext-"+run+tag+role
			shown := display(role)
			s.names[role] = ext
			if name, _ := shown.(string); name != "" {
				s.names[role] = name
			}
			v.exec(`INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role, parent_tenant_user_id, display_name) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
				id, s.id, users[role], ext, role, parent, shown)
			ids[role], parent = id, &id
		}
		account, free, tx, wallet, uw := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
		v.exec(`INSERT INTO trading_accounts (id, tenant_id, tenant_user_id, account_number) VALUES ($1, $2, $3, '1'), ($4, $2, NULL, '2')`, account, s.id, ids["F2"], free)
		v.exec(`INSERT INTO transactions (id, tenant_id, tenant_user_id, trading_account_id, external_transaction_id, symbol, lots, close_time, rebate_amount, rebate_usd, status, received_at)
			VALUES ($1, $2, $3, $4, 'OWNED', 'EURUSD', 1, $5, 7, 7, 'PROCESSED', $5), ($6, $2, NULL, $7, 'FREE', 'EURUSD', 1, $5, 7, 7, 'PROCESSED', $5)`,
			tx, s.id, ids["F2"], account, now.Add(-time.Minute), uuid.New(), free)
		v.exec(`INSERT INTO commission_transactions (tenant_id, transaction_id, beneficiary_tenant_user_id, role, base_amount, commission_amount) VALUES ($1, $2, $3, 'F1', 7, 7)`, s.id, tx, ids["F1"])
		v.exec(`INSERT INTO wallet_accounts (id, tenant_id, tenant_user_id) VALUES ($1, $2, $3)`, wallet, s.id, ids["F2"])
		v.exec(`INSERT INTO user_wallets (id, tenant_id, tenant_user_id, wallet_address) VALUES ($1, $2, $3, '0x3996d1e25b279a7e48e2fa831813a61866c66eb7')`, uw, s.id, ids["F2"])
		v.exec(`INSERT INTO withdrawals (tenant_id, tenant_user_id, wallet_account_id, user_wallet_id, amount, receive_amount, wallet_address, status, idempotency_key, requested_at)
			VALUES ($1, $2, $3, $4, 150, 149.8, '0x3996d1e25b279a7e48e2fa831813a61866c66eb7', 'PENDING_APPROVAL', $5, $6)`, s.id, ids["F2"], wallet, uw, s.id.String(), now.Add(-time.Minute))
		return s
	}
	sides := []side{
		seed("a", func(role string) any { return "Alpha " + run + role }),
		seed("b", func(role string) any { return "Beta " + run + role }),
		seed("c", func(role string) any { return map[string]any{"F0": nil, "F1": "", "F2": nil}[role] }),
	}
	for i, s := range sides {
		op := v.admin("OPERATOR", false, s.id)
		hidden := []string{"Shared " + run}
		for j, o := range sides {
			if j != i {
				for _, name := range o.names {
					hidden = append(hidden, name)
				}
			}
		}
		get := func(path string) reply {
			t.Helper()
			r := v.want(200, op, "GET", path, nil)
			for _, name := range hidden {
				if strings.Contains(r.raw, name) {
					t.Errorf("tenant %d: %s shows %q", i, path, name)
				}
			}
			return r
		}
		check := func(what string, got, want any) {
			t.Helper()
			if got != want {
				t.Errorf("tenant %d: %s = %v, want %v", i, what, got, want)
			}
		}
		members := get("/members").data
		var parent any
		for _, role := range roles {
			m := find(members, "role", role)
			check("member "+role, m["name"], s.names[role])
			check("parent of "+role, m["parent_name"], parent)
			parent = s.names[role]
		}
		check("f0 card", get("/tenants").list()[0].(obj)["f0"].(obj)["name"], s.names["F0"])
		agent := find(get("/agents").data, "tenant_id", s.id.String())
		check("agent", agent["name"], s.names["F1"])
		check("top trader", agent["top_traders"].([]any)[0].(obj)["name"], s.names["F2"])
		trades := get("/trades").data
		check("trade", find(trades, "ticket", "OWNED")["user_name"], s.names["F2"])
		check("unowned trade", find(trades, "ticket", "FREE")["user_name"], nil)
		check("withdrawal", get("/withdrawals").list()[0].(obj)["user_name"], s.names["F2"])
		if facts := get("/analytics").raw; !strings.Contains(facts, s.names["F1"]) {
			t.Errorf("tenant %d: analytics misses its agent", i)
		}
		for _, path := range []string{"/members", "/trades", "/withdrawals"} {
			check(path+" search own", len(get(path+"?search="+url.QueryEscape(s.names["F2"])).list()), 1)
			for _, name := range hidden {
				check(path+" search "+name, len(get(path+"?search="+url.QueryEscape(name)).list()), 0)
			}
		}
	}
}
