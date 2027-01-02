//go:build pgintegration

package module

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/featureflag"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

// Run against a database migrated with cmd/migrate that nothing else uses:
// WALLET_PG_TEST_DSN=postgres://... go test -tags pgintegration ./module/

type pgEnv struct {
	t        *testing.T
	db       *pgxpool.Pool
	e        *echo.Echo
	keys     *jwttest.Pair
	vaultMax atomic.Int64
	super    uuid.UUID
	// refundCheck stands in for payout-svc; nil answers that every refund is safe.
	refundCheck service.RefundCheckFunc
	// paymentCheck does the same for confirmations; nil answers paid in block 7.
	paymentCheck service.PaymentCheckFunc
	// screen stands in for payout-svc's sanctions lookup; nil accepts every address.
	screen service.AddressScreenFunc
	// chain stands in for payout-svc's reader of broker payments.
	chain *fakeChain
	// differing are the days whose statement differs from the recorded trades, per tenant.
	differing map[uuid.UUID][]string
}

// pgKeys is shared because generating an RSA key for every test is slow under -race.
// Tests in this package do not run in parallel.
var pgKeys *jwttest.Pair

func newPgEnv(t *testing.T) *pgEnv {
	t.Helper()
	dsn := os.Getenv("WALLET_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("WALLET_PG_TEST_DSN not set")
	}
	db, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)

	if pgKeys == nil {
		pgKeys = jwttest.NewPair(t)
	}
	p := &pgEnv{t: t, db: db, keys: pgKeys, e: echo.New(), chain: newFakeChain(), differing: map[uuid.UUID][]string{}}
	p.e.Use(middleware.RequestID())
	p.vaultMax.Store(200)
	p.super = p.admin(adminaccess.RoleSuperAdmin)
	p.flag(featureflag.Withdrawals, true)
	p.flag(featureflag.AutoWithdraw, true)

	log := logger.NewNopLogger()
	bus := messaging.NewMemoryBus(log)
	m := wire(db, log, telemetry.NewMetrics("wallet_pg_test"), p.keys.Verifier, bus, bus, settlementDeps{deposits: p.chain, statements: p.statements}, p.payoutWalletOptions(), p.options()...)
	m.Mount(p.e)
	return p
}

func equal[T comparable](t *testing.T, want, got T, msg ...any) {
	t.Helper()
	if want != got {
		t.Fatalf("got %v, want %v %v", got, want, msg)
	}
}

func contains(t *testing.T, s, part string) {
	t.Helper()
	if !strings.Contains(s, part) {
		t.Fatalf("%q does not contain %q", s, part)
	}
}

func (p *pgEnv) options() []service.WalletOption {
	return []service.WalletOption{
		service.WithApprovalThreshold(decimal.NewFromInt(100)),
		service.WithPayoutLimit(func() decimal.Decimal { return decimal.NewFromInt(p.vaultMax.Load()) }),
		service.WithRefundCheck(func(ctx context.Context, id uuid.UUID) (contracts.ChainCheck, error) {
			if p.refundCheck == nil {
				return contracts.ChainCheck{}, nil
			}
			return p.refundCheck(ctx, id)
		}),
		service.WithPaymentCheck(func(ctx context.Context, id uuid.UUID, hash string) (contracts.ChainCheck, error) {
			if p.paymentCheck == nil {
				return contracts.ChainCheck{Block: 7}, nil
			}
			return p.paymentCheck(ctx, id, hash)
		}),
	}
}

func (p *pgEnv) flags(ctx context.Context, key string, tenantID uuid.UUID) (bool, error) {
	return featureflag.Enabled(ctx, p.db, key, tenantID)
}

func (p *pgEnv) walletService(audit service.AuditFunc) service.WalletService {
	opts := append(p.options(), service.WithFlags(p.flags), service.WithAudit(audit))
	return service.NewWalletService(repository.NewTransactionManager(p.db), repository.NewWalletRepository(p.db),
		repository.NewWithdrawalRepository(p.db), repository.NewUserWalletRepository(p.db), repository.NewTenantUserRepository(p.db),
		repository.NewUserRepository(p.db), nil, database.NewOutboxRepository(p.db), opts...)
}

func (p *pgEnv) runner() *service.AutoWithdrawRunner {
	return service.NewAutoWithdrawRunner(repository.NewTransactionManager(p.db), repository.NewAutoWithdrawRepository(p.db),
		repository.NewUserWalletRepository(p.db), repository.NewWalletRepository(p.db), repository.NewWithdrawalRepository(p.db),
		p.walletService(nil), p.flags, nil)
}

func (p *pgEnv) run() {
	p.t.Helper()
	if err := p.runner().RunOnce(context.Background()); err != nil {
		p.t.Fatal(err)
	}
}

func (p *pgEnv) exec(sql string, args ...any) {
	p.t.Helper()
	if _, err := p.db.Exec(context.Background(), sql, args...); err != nil {
		p.t.Fatal(err)
	}
}

func (p *pgEnv) scan(dest any, sql string, args ...any) {
	p.t.Helper()
	if err := p.db.QueryRow(context.Background(), sql, args...).Scan(dest); err != nil {
		p.t.Fatalf("%v: %s", err, sql)
	}
}

func (p *pgEnv) count(sql string, args ...any) (n int) {
	p.t.Helper()
	p.scan(&n, sql, args...)
	return n
}

func (p *pgEnv) text(sql string, args ...any) (s string) {
	p.t.Helper()
	p.scan(&s, sql, args...)
	return s
}

func (p *pgEnv) flag(key string, on bool) {
	p.exec(`UPDATE feature_flags SET enabled = $2 WHERE key = $1`, key, on)
}

func (p *pgEnv) admin(role string, tenants ...uuid.UUID) uuid.UUID {
	id := uuid.New()
	p.exec(`INSERT INTO admins (id, email, password_hash, role) VALUES ($1, $2, 'x', $3)`, id, id.String()+"@pg.test", role)
	for _, tenant := range tenants {
		p.exec(`INSERT INTO admin_tenant_scopes (admin_id, tenant_id) VALUES ($1, $2)`, id, tenant)
	}
	return id
}

type pgMember struct {
	p              *pgEnv
	tenant, id     uuid.UUID
	userID         uint
	payout, wallet uuid.UUID
}

// member seeds a tenant with one F0, there for three days, whose balance came from a real adjustment, so the ledger adds up.
func (p *pgEnv) member(balance string) *pgMember {
	p.t.Helper()
	m := &pgMember{p: p, tenant: uuid.New(), id: uuid.New(), payout: uuid.New()}
	p.exec(`INSERT INTO tenants (id, code, name) VALUES ($1, $2, 'pg')`, m.tenant, m.tenant.String())
	p.scan(&m.userID, `INSERT INTO users (email, email_verified) VALUES ($1, TRUE) RETURNING id`, m.id.String()+"@pg.test")
	p.exec(`INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role, tree_path, created_at) VALUES ($1, $2, $3, $4::text, 'F0', $4::text, NOW() - INTERVAL '3 days')`,
		m.id, m.tenant, m.userID, m.id.String())
	p.exec(`INSERT INTO user_wallets (id, tenant_id, tenant_user_id, wallet_address, status, is_default) VALUES ($1, $2, $3, $4, 'ACTIVE', TRUE)`,
		m.payout, m.tenant, m.id, "0x1111111111111111111111111111111111111111")
	code, body := m.adjust(balance, "seed")
	equal(p.t, http.StatusOK, code, body)
	p.scan(&m.wallet, `SELECT id FROM wallet_accounts WHERE tenant_user_id = $1`, m.id)
	return m
}

func (p *pgEnv) call(admin uuid.UUID, method, path, body string) (int, string) {
	tok, err := p.keys.Signer.GenerateAdminAccessToken(admin.String(), "OPERATOR")
	if err != nil {
		return 0, err.Error()
	}
	return p.do(tok, method, path, body)
}

func (p *pgEnv) do(token, method, path, body string) (int, string) {
	req := httptest.NewRequest(method, "/api/v1/wallet"+path, bytes.NewBufferString(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	p.e.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func (p *pgEnv) superPost(path, body string) int {
	code, _ := p.call(p.super, http.MethodPost, path, body)
	return code
}

func (m *pgMember) path() string { return m.tenant.String() + "/" + m.id.String() }

func (m *pgMember) account(action string) string { return "/accounts/" + m.path() + "/" + action }

func (m *pgMember) adjust(amount, key string) (int, string) {
	return m.p.call(m.p.super, http.MethodPost, m.account("adjust"), fmt.Sprintf(`{"amount":%q,"reason":"test","idempotency_key":%q}`, amount, key))
}

func (m *pgMember) token() string {
	tok, err := m.p.keys.Signer.GenerateAccessToken(security.UserTokenClaims{UserID: m.userID, TenantID: m.tenant, TenantUserID: m.id, Role: "F0"})
	if err != nil {
		panic(err)
	}
	return tok
}

func (m *pgMember) withdraw(amount, key string) (int, string) {
	return m.p.do(m.token(), http.MethodPost, "/withdrawals/request", fmt.Sprintf(
		`{"tenant_id":%q,"tenant_user_id":%q,"user_wallet_id":%q,"amount":%q,"idempotency_key":%q}`, m.tenant, m.id, m.payout, amount, key))
}

func (m *pgMember) mustWithdraw(amount, key, wantStatus string) string {
	m.p.t.Helper()
	code, body := m.withdraw(amount, key)
	equal(m.p.t, http.StatusCreated, code, body)
	var res struct {
		Data struct{ ID, Status, Source string }
	}
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		m.p.t.Fatal(err)
	}
	equal(m.p.t, wantStatus+"/MANUAL", res.Data.Status+"/"+res.Data.Source)
	return res.Data.ID
}

func (m *pgMember) enableAuto(threshold string) {
	m.p.t.Helper()
	code, body := m.p.do(m.token(), http.MethodPut, "/auto-withdraw", fmt.Sprintf(
		`{"tenant_id":%q,"tenant_user_id":%q,"enabled":true,"threshold":%q,"user_wallet_id":%q}`, m.tenant, m.id, threshold, m.payout))
	equal(m.p.t, http.StatusOK, code, body)
}

func (m *pgMember) payoutEvents() int {
	return m.p.count(`SELECT COUNT(*) FROM outbox_messages WHERE service = 'wallet-svc' AND key = $1`, m.id.String())
}

func (m *pgMember) withdrawals() int {
	return m.p.count(`SELECT COUNT(*) FROM withdrawals WHERE tenant_user_id = $1`, m.id)
}

// requireBalances also proves that ledger rows sum to the account and form one unbroken chain.
func (m *pgMember) requireBalances(available, pending string) {
	m.p.t.Helper()
	want := available + "/" + pending
	equal(m.p.t, want, m.p.text(
		`SELECT trim_scale(available_balance)::text || '/' || trim_scale(pending_balance)::text FROM wallet_accounts WHERE id = $1`, m.wallet), "account")
	equal(m.p.t, want, m.p.text(
		`SELECT trim_scale(SUM(available_after - available_before))::text || '/' || trim_scale(SUM(pending_after - pending_before))::text
		 FROM wallet_ledgers WHERE wallet_account_id = $1`, m.wallet), "ledger sum")
	equal(m.p.t, 0, m.p.count(`
		SELECT COUNT(*) FROM (
			SELECT available_before, pending_before, held_before, LAG(available_after) OVER w AS prev_available,
			       LAG(pending_after) OVER w AS prev_pending, LAG(held_after) OVER w AS prev_held
			FROM wallet_ledgers WHERE wallet_account_id = $1 WINDOW w AS (ORDER BY created_at, id)
		) l WHERE prev_available <> available_before OR prev_pending <> pending_before OR prev_held <> held_before`, m.wallet), "broken ledger chain")
	m.p.requireHeldInvariant(m.tenant)
}

// parallel starts every function at once and returns their results in order.
func parallel(fns ...func() int) []int {
	start := make(chan struct{})
	codes := make([]int, len(fns))
	var wg sync.WaitGroup
	for i, fn := range fns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			codes[i] = fn()
		}()
	}
	close(start)
	wg.Wait()
	return codes
}

func repeat(n int, fn func() int) []func() int {
	fns := make([]func() int, n)
	for i := range fns {
		fns[i] = fn
	}
	return fns
}

func tally(codes []int, code int) (n int) {
	for _, c := range codes {
		if c == code {
			n++
		}
	}
	return n
}

func TestPG_ConcurrentApprovalsSendOnce(t *testing.T) {
	p := newPgEnv(t)
	m := p.member("500")
	id := m.mustWithdraw("150", "k", "PENDING_APPROVAL")
	equal(t, 0, m.payoutEvents(), "nothing may reach payout before approval")
	equal(t, 1, p.count(`SELECT COUNT(*) FROM outbox_messages WHERE service = 'wallet-svc-notifications' AND key = $1`, id))
	m.requireBalances("350", "150")

	approve := func() int { return p.superPost("/withdrawals/"+id+"/approve", "") }
	codes := parallel(repeat(20, approve)...)
	equal(t, 1, tally(codes, http.StatusOK), codes)
	equal(t, 19, tally(codes, http.StatusConflict), codes)
	equal(t, http.StatusConflict, approve())
	equal(t, 1, m.payoutEvents())
	equal(t, "PENDING/"+p.super.String(), p.text(`SELECT status || '/' || approved_by::text FROM withdrawals WHERE id = $1 AND approved_at IS NOT NULL`, id))
	equal(t, 1, p.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE target_id = $1 AND action = 'withdrawal.approve' AND tenant_id = $2`, id, m.tenant))
	m.requireBalances("350", "150")

	// Exactly at the threshold nobody has to approve; a replayed request sends nothing again.
	m.mustWithdraw("100", "small", "PENDING")
	m.mustWithdraw("100", "small", "PENDING")
	equal(t, 2, m.payoutEvents())
}

func TestPG_ApproveRacingReject(t *testing.T) {
	p := newPgEnv(t)
	for range 15 {
		m := p.member("150")
		id := m.mustWithdraw("150", "k", "PENDING_APPROVAL")
		approve := func() int { return p.superPost("/withdrawals/"+id+"/approve", "") }
		reject := func() int { return p.superPost("/withdrawals/"+id+"/reject", `{"reason":"no"}`) }
		codes := parallel(approve, reject, approve, reject)
		equal(t, 1, tally(codes, http.StatusOK), codes)
		equal(t, 3, tally(codes, http.StatusConflict), codes)
		if p.text(`SELECT status FROM withdrawals WHERE id = $1`, id) == "PENDING" {
			equal(t, 1, m.payoutEvents())
			m.requireBalances("0", "150")
		} else {
			equal(t, 0, m.payoutEvents())
			m.requireBalances("150", "0")
			equal(t, 1, p.count(`SELECT COUNT(*) FROM wallet_ledgers WHERE reference_id = $1 AND type = 'WITHDRAW_REFUND'`, id))
		}
		equal(t, 1, p.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE target_id = $1`, id))
	}
}

func TestPG_RepeatedRejectRefundsOnce(t *testing.T) {
	p := newPgEnv(t)
	m := p.member("150")
	id := m.mustWithdraw("150", "k", "PENDING_APPROVAL")
	reject := func() int { return p.superPost("/withdrawals/"+id+"/reject", `{"reason":"no"}`) }
	codes := parallel(repeat(20, reject)...)
	equal(t, 1, tally(codes, http.StatusOK), codes)
	equal(t, 19, tally(codes, http.StatusConflict), codes)
	equal(t, http.StatusConflict, reject())
	equal(t, http.StatusConflict, p.superPost("/withdrawals/"+id+"/approve", ""))
	equal(t, 1, p.count(`SELECT COUNT(*) FROM wallet_ledgers WHERE reference_id = $1 AND type = 'WITHDRAW_REFUND'`, id))
	equal(t, 0, m.payoutEvents())
	m.requireBalances("150", "0")
}

func TestPG_ApprovalIsAtomicWithAudit(t *testing.T) {
	p := newPgEnv(t)
	m := p.member("150")
	id := uuid.MustParse(m.mustWithdraw("150", "k", "PENDING_APPROVAL"))
	broken := p.walletService(func(context.Context, adminaccess.Entry) error { return errors.New("audit down") })
	if _, err := broken.ApproveWithdrawal(context.Background(), id, p.super, true); err == nil {
		t.Fatal("approval must fail when it cannot be audited")
	}
	equal(t, "PENDING_APPROVAL", p.text(`SELECT status FROM withdrawals WHERE id = $1`, id))
	equal(t, 0, m.payoutEvents())
}

func TestPG_FrozenWallet(t *testing.T) {
	p := newPgEnv(t)
	m := p.member("300")
	id := m.mustWithdraw("150", "k", "PENDING_APPROVAL")
	equal(t, http.StatusBadRequest, p.superPost(m.account("freeze"), `{"reason":"  "}`))
	equal(t, http.StatusOK, p.superPost(m.account("freeze"), `{"reason":"fraud check"}`))
	equal(t, http.StatusConflict, p.superPost(m.account("freeze"), `{"reason":"again"}`))

	code, body := m.withdraw("20", "k2")
	equal(t, http.StatusUnprocessableEntity, code, body)
	equal(t, http.StatusUnprocessableEntity, p.superPost("/withdrawals/"+id+"/approve", ""))
	equal(t, 0, m.payoutEvents())

	_, body = p.call(p.super, http.MethodGet, "/balances/"+m.path(), "")
	contains(t, body, `"frozen_reason":"fraud check"`)
	_, body = p.do(m.token(), http.MethodGet, "/balances/"+m.path(), "")
	contains(t, body, `"status":"FROZEN"`)
	if strings.Contains(body, "fraud check") {
		t.Fatal("the freeze reason is for admins only")
	}

	p.exec(`INSERT INTO auto_withdraw_configs (tenant_id, tenant_user_id, enabled, threshold, user_wallet_id) VALUES ($1, $2, TRUE, 10, $3)`, m.tenant, m.id, m.payout)
	equal(t, http.StatusOK, p.superPost("/withdrawals/"+id+"/reject", `{"reason":"fraud"}`))
	p.run()
	equal(t, 1, m.withdrawals(), "no automatic withdrawal from a frozen wallet")
	m.requireBalances("300", "0")

	equal(t, http.StatusOK, p.superPost(m.account("unfreeze"), `{"reason":"cleared"}`))
	equal(t, http.StatusConflict, p.superPost(m.account("unfreeze"), `{"reason":"cleared"}`))
	equal(t, 1, p.count(`SELECT COUNT(*) FROM wallet_accounts WHERE id = $1 AND status = 'ACTIVE' AND frozen_reason IS NULL AND frozen_at IS NULL AND frozen_by IS NULL`, m.wallet))
	m.mustWithdraw("20", "k3", "PENDING")
	m.requireBalances("280", "20")
}

func TestPG_FreezeRacingApprove(t *testing.T) {
	p := newPgEnv(t)
	for range 10 {
		m := p.member("150")
		id := m.mustWithdraw("150", "k", "PENDING_APPROVAL")
		codes := parallel(
			func() int { return p.superPost("/withdrawals/"+id+"/approve", "") },
			func() int { return p.superPost(m.account("freeze"), `{"reason":"x"}`) })
		equal(t, http.StatusOK, codes[1])
		if codes[0] == http.StatusOK {
			equal(t, 1, m.payoutEvents())
		} else {
			equal(t, http.StatusUnprocessableEntity, codes[0])
			equal(t, 0, m.payoutEvents())
		}
	}
}

func TestPG_AdjustRacingWithdraw(t *testing.T) {
	p := newPgEnv(t)
	for range 15 {
		m := p.member("100")
		codes := parallel(
			func() int { code, _ := m.adjust("-60", "a"); return code },
			func() int { code, _ := m.withdraw("60", "w"); return code })
		if codes[0] == http.StatusOK {
			equal(t, http.StatusBadRequest, codes[1])
			m.requireBalances("40", "0")
		} else {
			equal(t, http.StatusUnprocessableEntity, codes[0])
			equal(t, http.StatusCreated, codes[1])
			m.requireBalances("40", "60")
		}
	}
}

func TestPG_AdjustIdempotencyAndRules(t *testing.T) {
	p := newPgEnv(t)
	m := p.member("100")
	codes := parallel(repeat(8, func() int { code, _ := m.adjust("12.345678", "once"); return code })...)
	equal(t, 8, tally(codes, http.StatusOK), codes)
	m.requireBalances("112.345678", "0")
	equal(t, 1, p.count(`SELECT COUNT(*) FROM wallet_adjustments a JOIN wallet_ledgers l ON l.reference_id = a.id
		WHERE a.tenant_id = $1 AND a.idempotency_key = 'once' AND l.type = 'ADJUSTMENT' AND l.reference_type = 'ADMIN'`, m.tenant))
	equal(t, 2, p.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE tenant_id = $1 AND action = 'wallet.adjust'`, m.tenant))

	equal(t, "test", p.text(`SELECT DISTINCT new_value->>'reason' FROM admin_audit_logs WHERE tenant_id = $1 AND action = 'wallet.adjust'`, m.tenant))

	// The replay names the original adjustment; another reason or another user is a different request.
	_, first := m.adjust("12.345678", "once")
	contains(t, first, p.text(`SELECT id::text FROM wallet_adjustments WHERE tenant_id = $1 AND idempotency_key = 'once'`, m.tenant))
	equal(t, http.StatusConflict, p.superPost(m.account("adjust"), `{"amount":"12.345678","reason":"other","idempotency_key":"once"}`))

	var userID, colleague string
	p.scan(&userID, `INSERT INTO users (email) VALUES ($1) RETURNING id::text`, uuid.NewString()+"@pg.test")
	p.scan(&colleague, `INSERT INTO tenant_users (tenant_id, user_id, external_user_uuid, role) VALUES ($1, $2::text::bigint, $2::text, 'F2') RETURNING id::text`, m.tenant, userID)
	shared := `{"amount":"5","reason":"test","idempotency_key":"shared"}`
	codes = parallel(
		func() int { return p.superPost(m.account("adjust"), shared) },
		func() int { return p.superPost("/accounts/"+m.tenant.String()+"/"+colleague+"/adjust", shared) })
	equal(t, 1, tally(codes, http.StatusOK), codes)
	equal(t, 1, tally(codes, http.StatusConflict), codes)
	equal(t, 1, p.count(`SELECT COUNT(*) FROM wallet_adjustments WHERE tenant_id = $1 AND idempotency_key = 'shared'`, m.tenant))
	if codes[0] == http.StatusOK {
		code, _ := m.adjust("-5", "undo")
		equal(t, http.StatusOK, code)
	}
	rows := p.count(`SELECT COUNT(*) FROM wallet_ledgers WHERE wallet_account_id = $1`, m.wallet)

	for name, tc := range map[string]struct {
		amount, key string
		want        int
	}{
		"key reused with another amount": {"13", "once", http.StatusConflict},
		"below zero":                     {"-112.345679", "b", http.StatusUnprocessableEntity},
		"zero":                           {"0", "c", http.StatusBadRequest},
		"seven decimals":                 {"1.0000001", "d", http.StatusBadRequest},
		"not a number":                   {"abc", "e", http.StatusBadRequest},
		"too large":                      {"1e13", "f", http.StatusBadRequest},
		"no key":                         {"1", "", http.StatusBadRequest},
		"long key":                       {"1", strings.Repeat("k", 65), http.StatusBadRequest},
	} {
		code, body := m.adjust(tc.amount, tc.key)
		equal(t, tc.want, code, name, body)
	}
	code, _ := m.adjust("-112.345678", "all")
	equal(t, http.StatusOK, code)
	m.requireBalances("0", "0")

	code, body := p.call(p.super, http.MethodGet, m.account("ledger")+"?page=1&page_size=2", "")
	equal(t, http.StatusOK, code)
	var res struct {
		Data []struct {
			AvailableAfter string `json:"available_after"`
		}
	}
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatal(err)
	}
	equal(t, 2, len(res.Data), body)
	equal(t, "0", res.Data[0].AvailableAfter, "newest first")
	contains(t, body, fmt.Sprintf(`:%d`, rows+1))
}

func TestPG_AutoWithdrawOncePerDayAcrossReplicas(t *testing.T) {
	p := newPgEnv(t)
	m := p.member("550")
	m.enableAuto("50")

	codes := parallel(repeat(8, func() int {
		if err := p.runner().RunOnce(context.Background()); err != nil {
			t.Error(err)
			return 1
		}
		return 0
	})...)
	equal(t, 8, tally(codes, 0))
	equal(t, "AUTO/PENDING_APPROVAL/200", p.text(
		`SELECT string_agg(source || '/' || status || '/' || trim_scale(amount)::text, ',') FROM withdrawals WHERE tenant_user_id = $1`, m.id))
	equal(t, 0, m.payoutEvents(), "auto withdrawals obey the approval threshold")
	m.requireBalances("350", "200")

	// Finished the same day: still no second one, even when the attempt mark is lost.
	id := p.text(`SELECT id::text FROM withdrawals WHERE tenant_user_id = $1`, m.id)
	equal(t, http.StatusOK, p.superPost("/withdrawals/"+id+"/reject", `{"reason":"no"}`))
	p.run()
	p.exec(`UPDATE auto_withdraw_configs SET last_attempt_at = NULL WHERE tenant_user_id = $1`, m.id)
	p.run()
	equal(t, 1, m.withdrawals())
	m.requireBalances("550", "0")

	code, body := m.withdraw("20", "auto:"+m.id.String()+":20300101")
	equal(t, http.StatusBadRequest, code, body)
}

func TestPG_AutoWithdrawSkipsAndErrors(t *testing.T) {
	p := newPgEnv(t)
	attempt := func(m *pgMember) string {
		return p.text(`SELECT COALESCE(last_attempt_at::text, 'never') || '|' || COALESCE(last_error, '') FROM auto_withdraw_configs WHERE tenant_user_id = $1`, m.id)
	}

	low := p.member("49.999999")
	low.enableAuto("50")
	busy := p.member("300")
	busy.enableAuto("50")
	busy.mustWithdraw("20", "manual", "PENDING")
	off := p.member("300")
	off.enableAuto("50")
	p.exec(`INSERT INTO feature_flag_overrides (flag_key, tenant_id, enabled) VALUES ('auto_withdraw', $1, FALSE)`, off.tenant)
	p.run()
	equal(t, 0, low.withdrawals())
	equal(t, 1, busy.withdrawals())
	equal(t, 0, off.withdrawals())
	equal(t, "never|", attempt(off), "a switched-off feature is not an attempt")
	_, body := p.do(off.token(), http.MethodGet, "/auto-withdraw/"+off.path(), "")
	contains(t, body, `"available":false`)

	// The payout wallet was disabled later: one recorded failure, no hot loop, retried after new settings.
	bad := p.member("80")
	bad.enableAuto("50")
	p.exec(`UPDATE user_wallets SET status = 'DISABLED' WHERE id = $1`, bad.payout)
	p.run()
	first := attempt(bad)
	contains(t, first, "payout wallet not found")
	p.run()
	equal(t, first, attempt(bad))
	equal(t, 0, bad.withdrawals())
	bad.requireBalances("80", "0")
	p.exec(`UPDATE user_wallets SET status = 'ACTIVE' WHERE id = $1`, bad.payout)
	bad.enableAuto("50")
	p.run()
	equal(t, 1, bad.withdrawals())
	if got := attempt(bad); strings.HasPrefix(got, "never") || !strings.HasSuffix(got, "|") {
		t.Fatalf("unexpected attempt state %q", got)
	}
	bad.requireBalances("0", "80")
}

func TestPG_LimitsAndFlag(t *testing.T) {
	p := newPgEnv(t)
	m := p.member("900")
	code, body := p.do(m.token(), http.MethodGet, "/withdrawals/limits", "")
	equal(t, http.StatusOK, code)
	contains(t, body, `{"min_amount":"10","max_amount":"200","approval_threshold":"100","fee":"0.2","auto_approve_remaining":"100"}`)

	code, body = m.withdraw("200.000001", "big")
	equal(t, http.StatusUnprocessableEntity, code, body)
	m.requireBalances("900", "0")

	id := m.mustWithdraw("180", "k", "PENDING_APPROVAL")
	approve := func() int { return p.superPost("/withdrawals/"+id+"/approve", "") }
	p.vaultMax.Store(150)
	equal(t, http.StatusUnprocessableEntity, approve())
	p.vaultMax.Store(200)

	p.flag(featureflag.Withdrawals, false)
	equal(t, http.StatusUnprocessableEntity, approve())
	code, _ = m.withdraw("20", "k2")
	equal(t, http.StatusUnprocessableEntity, code)
	m.mustWithdraw("180", "k", "PENDING_APPROVAL") // a replay still answers
	equal(t, 0, m.payoutEvents())
	p.flag(featureflag.Withdrawals, true)
	equal(t, http.StatusOK, approve())
	m.requireBalances("720", "180")
}

func TestPG_TenantScopeAndAudit(t *testing.T) {
	p := newPgEnv(t)
	m, other := p.member("300"), p.member("300")
	operator := p.admin("OPERATOR", other.tenant)
	id := m.mustWithdraw("150", "k", "PENDING_APPROVAL")
	p.exec(`INSERT INTO trading_accounts (id, tenant_id, tenant_user_id, account_number) VALUES ($1, $1, $2, '1')`, m.tenant, m.id)
	trade := fmt.Sprintf(`{"tenant_id":%q,"tenant_user_id":%q,"trading_account_id":%q,"external_transaction_id":"t1","symbol":"XAUUSD","lots":"1","close_time":%q,"rebate_amount":"10","rebate_currency":"USD"}`,
		m.tenant, m.id, m.tenant, time.Now().UTC().Format(time.RFC3339))
	clawback := fmt.Sprintf(`{"tenant_id":%q,"external_transaction_id":"cb","original_external_transaction_id":"t1","recall_amount":"4","currency":"USD"}`, m.tenant)
	query := "?tenant_id=" + m.tenant.String() + "&tenant_user_id=" + m.id.String()

	for _, r := range []struct{ method, path, body string }{
		{"POST", "/trades/ingest", trade},
		{"POST", "/trades/clawback", clawback},
		{"POST", "/tree/register-trader", fmt.Sprintf(`{"tenant_id":%q,"user_id":1,"external_uuid":"x"}`, m.tenant)},
		{"POST", "/withdrawals/" + id + "/approve", ""},
		{"POST", "/withdrawals/" + id + "/reject", `{"reason":"x"}`},
		{"POST", "/withdrawals/" + id + "/confirm", fmt.Sprintf(`{"tx_hash":"0x%s","block_number":1}`, strings.Repeat("a", 64))},
		{"POST", "/withdrawals/" + id + "/fail", `{"reason":"x"}`},
		{"POST", m.account("freeze"), `{"reason":"x"}`},
		{"POST", m.account("unfreeze"), `{"reason":"x"}`},
		{"POST", m.account("adjust"), `{"amount":"1","reason":"x","idempotency_key":"x"}`},
		{"POST", other.account("adjust"), `{"amount":"1","reason":"x","idempotency_key":"x"}`}, // in scope, but super admin only
		{"GET", m.account("ledger"), ""},
		{"GET", "/balances/" + m.path(), ""},
		{"GET", "/withdrawals/" + m.path(), ""},
		{"GET", "/withdrawals" + query, ""},
		{"GET", "/withdrawals/" + other.path() + query, ""}, // the query wins over the path in this handler
		{"GET", "/trades?tenantId=" + m.tenant.String() + "&tenantUserId=" + m.id.String(), ""},
		{"GET", "/analytics/overview/" + m.path(), ""},
		{"GET", "/tree/" + m.path(), ""},
		{"GET", "/payout-wallets/" + m.path(), ""},
		{"GET", "/auto-withdraw/" + m.path(), ""},
	} {
		code, body := p.call(operator, r.method, r.path, r.body)
		equal(t, http.StatusForbidden, code, r.method, r.path, body)
	}
	code, _ := p.call(operator, "GET", "/tree/"+other.tenant.String()+"/"+m.id.String(), "")
	equal(t, http.StatusNotFound, code, "own tenant with a foreign user")
	code, _ = p.call(operator, "GET", other.account("ledger"), "")
	equal(t, http.StatusOK, code)
	equal(t, 0, p.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE admin_id = $1`, operator))

	p.exec(`UPDATE admins SET status = 'DISABLED' WHERE id = $1`, operator)
	code, _ = p.call(operator, "GET", other.account("ledger"), "")
	equal(t, http.StatusUnauthorized, code, "a disabled admin is out immediately")

	// confirm and fail stay reserved for NEEDS_REVIEW.
	equal(t, http.StatusConflict, p.superPost("/withdrawals/"+id+"/fail", `{"reason":"x"}`))
	equal(t, http.StatusNotFound, p.superPost("/withdrawals/"+uuid.NewString()+"/approve", ""))

	code, body := p.call(p.super, "POST", "/trades/ingest", trade)
	equal(t, http.StatusOK, code, body)
	code, body = p.call(p.super, "POST", "/trades/clawback", clawback)
	equal(t, http.StatusOK, code, body)
	m.requireBalances("150", "150")
	equal(t, "6", m.held())
	for _, action := range []string{"trade.ingest", "trade.clawback"} {
		equal(t, 1, p.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE admin_id = $1 AND tenant_id = $2 AND action = $3`, p.super, m.tenant, action))
	}
}

func TestPG_ApprovalCountsTheLast24Hours(t *testing.T) {
	p := newPgEnv(t)
	limits := func(m *pgMember) string {
		_, body := p.do(m.token(), http.MethodGet, "/withdrawals/limits", "")
		return body
	}
	status := func(where string, id uuid.UUID) string {
		return p.text(`SELECT COALESCE(string_agg(status || '/' || trim_scale(amount)::text, ',' ORDER BY amount), '') FROM withdrawals WHERE tenant_user_id = $1 AND `+where, id)
	}

	// Ten parallel requests of 40: only two fit under 100 whatever the order.
	for range 5 {
		m := p.member("1000")
		var n atomic.Int64
		codes := parallel(repeat(10, func() int { code, _ := m.withdraw("40", fmt.Sprint("p", n.Add(1))); return code })...)
		equal(t, 10, tally(codes, http.StatusCreated), codes)
		equal(t, 2, p.count(`SELECT COUNT(*) FROM withdrawals WHERE tenant_user_id = $1 AND status = 'PENDING'`, m.id))
		equal(t, 8, p.count(`SELECT COUNT(*) FROM withdrawals WHERE tenant_user_id = $1 AND status = 'PENDING_APPROVAL'`, m.id))
		equal(t, 2, m.payoutEvents())
		contains(t, limits(m), `"auto_approve_remaining":"0"`)
		m.requireBalances("600", "400")
	}

	m := p.member("1000")
	m.mustWithdraw("60", "a", "PENDING")
	contains(t, limits(m), `"auto_approve_remaining":"40"`)
	over := m.mustWithdraw("40.000001", "b", "PENDING_APPROVAL")
	equal(t, http.StatusOK, p.superPost("/withdrawals/"+over+"/reject", `{"reason":"no"}`))
	contains(t, limits(m), `"auto_approve_remaining":"40"`) // FAILED does not count
	m.mustWithdraw("40", "c", "PENDING")
	big := m.mustWithdraw("10", "d", "PENDING_APPROVAL")
	equal(t, http.StatusOK, p.superPost("/withdrawals/"+big+"/approve", ""))
	p.exec(`UPDATE withdrawals SET requested_at = NOW() - INTERVAL '24 hours 1 second' WHERE tenant_user_id = $1 AND idempotency_key = 'c'`, m.id)
	contains(t, limits(m), `"auto_approve_remaining":"40"`) // neither approved nor older ones count
	m.mustWithdraw("40", "e", "PENDING")

	// AUTO adds up with a finished manual withdrawal.
	auto := p.member("150")
	auto.mustWithdraw("60", "a", "PENDING")
	p.exec(`UPDATE withdrawals SET status = 'CONFIRMED' WHERE tenant_user_id = $1`, auto.id)
	auto.enableAuto("50")
	p.run()
	equal(t, "PENDING_APPROVAL/90", status("source = 'AUTO'", auto.id))

	_, body := p.call(p.super, http.MethodGet, "/withdrawals/limits", "")
	if strings.Contains(body, "auto_approve_remaining") {
		t.Fatal("admins have no allowance of their own", body)
	}
}

func TestPG_UsersNeverSeeAdminIDs(t *testing.T) {
	p := newPgEnv(t)
	m := p.member("500")
	approved, rejected := m.mustWithdraw("150", "a", "PENDING_APPROVAL"), m.mustWithdraw("120", "r", "PENDING_APPROVAL")
	equal(t, http.StatusOK, p.superPost("/withdrawals/"+approved+"/approve", ""))
	equal(t, http.StatusOK, p.superPost("/withdrawals/"+rejected+"/reject", `{"reason":"no"}`))
	for _, path := range []string{"/withdrawals", "/withdrawals/" + m.path()} {
		code, body := p.do(m.token(), http.MethodGet, path, "")
		equal(t, http.StatusOK, code)
		contains(t, body, approved)
		if strings.Contains(body, p.super.String()) {
			t.Fatal("admin id shown to a user", body)
		}
	}
	_, body := m.withdraw("150", "a")
	contains(t, body, `"approved_at"`)
	if strings.Contains(body, p.super.String()) {
		t.Fatal("admin id shown on a replayed request", body)
	}
	_, body = p.call(p.super, http.MethodGet, "/withdrawals/"+m.path(), "")
	contains(t, body, `"approved_by":"`+p.super.String())
	contains(t, body, `"reviewed_by":"`+p.super.String())
}

// child links a new member under m and returns it with one trading account.
func (m *pgMember) child(role string, linkedAt time.Time) *pgMember {
	m.p.t.Helper()
	c := &pgMember{p: m.p, tenant: m.tenant, id: uuid.New()}
	m.p.scan(&c.userID, `INSERT INTO users (email) VALUES ($1) RETURNING id`, c.id.String()+"@pg.test")
	m.p.exec(`INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role, parent_tenant_user_id, tree_path, linked_at)
		SELECT $1, $2, $3, $4::text, $5, id, COALESCE(NULLIF(tree_path, ''), id::text) || '/' || $4::text, $7 FROM tenant_users WHERE id = $6`,
		c.id, c.tenant, c.userID, c.id.String(), role, m.id, linkedAt)
	m.p.exec(`INSERT INTO trading_accounts (id, tenant_id, tenant_user_id, account_number) VALUES ($1, $2, $1, $3)`, c.id, c.tenant, c.id.String()[:8])
	return c
}

func (m *pgMember) trade(ticket, lots string, closed time.Time) {
	m.p.t.Helper()
	code, body := m.p.call(m.p.super, http.MethodPost, "/trades/ingest", fmt.Sprintf(
		`{"tenant_id":%q,"tenant_user_id":%q,"trading_account_id":%q,"external_transaction_id":%q,"symbol":"XAUUSD","lots":%q,"close_time":%q,"rebate_amount":"1000","rebate_currency":"USD"}`,
		m.tenant, m.id, m.id, ticket, lots, closed.Format(time.RFC3339)))
	equal(m.p.t, http.StatusOK, code, body)
}

func TestPG_TradesHideUplineIncome(t *testing.T) {
	p := newPgEnv(t)
	f0 := p.member("1")
	linked := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second).Add(500 * time.Millisecond)
	f1 := f0.child("F1", linked.Add(-time.Hour))
	f2 := f1.child("F2", linked)
	p.exec(`INSERT INTO commission_agreements (tenant_id, parent_tenant_user_id, child_tenant_user_id, rate, effective_from, created_by)
		VALUES ($1, $2, $3, 70, $4, $2), ($1, $3, NULL, 40, $4, $3)`, f0.tenant, f0.id, f1.id, linked.Add(-time.Hour))
	f2.trade("before", "8", linked.Add(-time.Second))
	f2.trade("at-link", "1", linked.Truncate(time.Second))
	f2.trade("after", "2", linked.Add(time.Hour))
	f1.trade("f1-old", "4", linked.Add(-2*time.Hour))
	code, body := p.call(p.super, http.MethodPost, "/trades/clawback", fmt.Sprintf(
		`{"tenant_id":%q,"external_transaction_id":"cb","original_external_transaction_id":"after","recall_amount":"500","currency":"USD"}`, f0.tenant))
	equal(t, http.StatusOK, code, body)
	p.exec(`INSERT INTO transactions (tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type, symbol, lots, close_time, rebate_amount, rebate_currency, rebate_usd, status)
		VALUES ($1, $2, $2, 'pending', 'TRADE', 'XAUUSD', 0, NOW(), 1000, 'USD', 1000, 'PENDING')`, f0.tenant, f2.id)

	rebates := func(code int, body string) string {
		t.Helper()
		equal(t, http.StatusOK, code, body)
		var res struct {
			Data []struct {
				Ticket    string
				RebateUsd decimal.Decimal
			}
		}
		if err := json.Unmarshal([]byte(body), &res); err != nil {
			t.Fatal(err)
		}
		byTicket := map[string]string{}
		for _, r := range res.Data {
			byTicket[r.Ticket] = r.RebateUsd.String()
		}
		return fmt.Sprint(byTicket["before"], " ", byTicket["after"], " ", byTicket["cb"], " ", byTicket["pending"])
	}
	for _, tc := range []struct {
		m    *pgMember
		want string
	}{{f0, "1000 1000 -500 "}, {f1, "700 700 -350 "}, {f2, "280 280 -140 0"}} {
		equal(t, tc.want, rebates(p.do(tc.m.token(), http.MethodGet, "/trades", "")))
		equal(t, tc.want, rebates(p.do(tc.m.token(), http.MethodGet, "/trades/"+tc.m.path(), "")))
		admin := "1000 1000 -500 1000"
		if tc.m == f0 { // nobody was paid for the pending one yet: only its trader has it
			admin = tc.want
		}
		equal(t, admin, rebates(p.call(p.super, http.MethodGet, "/trades/"+tc.m.path(), "")), "admin")
	}

	// F1 counts own trades (4) and the F2's that were split under him (8+1+2); F2 counts all of theirs.
	txs := repository.NewTransactionRepository(p.db)
	from, to := linked.Add(-24*time.Hour), time.Now().Add(time.Hour)
	for viewer, want := range map[uuid.UUID]string{f1.id: "15", f2.id: "11"} {
		ids := []uuid.UUID{f2.id}
		if viewer == f1.id {
			ids = append(ids, f1.id)
		}
		sum, err := txs.GetPeriodVolumeSumByUsers(context.Background(), f0.tenant, viewer, ids, from, to)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, want, sum.String())
	}
	code, body = p.do(f1.token(), http.MethodGet, "/analytics/overview", "")
	equal(t, http.StatusOK, code, body)
	contains(t, body, `"totalVolume":"15"`)
	contains(t, body, `"lots":"11"`)

	// An inactive membership, user or tenant locks the viewer out; an admin still reads.
	for _, sql := range []string{
		`UPDATE tenant_users SET status = $2 WHERE id = $1`,
		`UPDATE users SET status = $2 WHERE id = (SELECT user_id FROM tenant_users WHERE id = $1)`,
		`UPDATE tenants SET status = $2 WHERE id = (SELECT tenant_id FROM tenant_users WHERE id = $1)`,
	} {
		p.exec(sql, f2.id, "DISABLED")
		for _, path := range []string{"/trades", "/trades/after", "/analytics/overview"} {
			code, body = p.do(f2.token(), http.MethodGet, path, "")
			equal(t, http.StatusForbidden, code, sql, path, body)
		}
		code, body = p.call(p.super, http.MethodGet, "/trades/"+f2.path(), "")
		equal(t, http.StatusOK, code, body)
		p.exec(sql, f2.id, "ACTIVE")
	}
	code, _ = p.do(f2.token(), http.MethodGet, "/trades", "")
	equal(t, http.StatusOK, code)
}

func TestPG_RefundAfterReviewNeedsReason(t *testing.T) {
	p := newPgEnv(t)
	m := p.member("100")
	id := m.mustWithdraw("60", "k", "PENDING")
	p.exec(`UPDATE withdrawals SET status = 'NEEDS_REVIEW' WHERE id = $1`, id)
	for _, body := range []string{"", "{}", `{"reason":""}`, `{"reason":" \t\n "}`, fmt.Sprintf(`{"reason":%q}`, strings.Repeat("x", 501))} {
		equal(t, http.StatusBadRequest, p.superPost("/withdrawals/"+id+"/fail", body), body)
	}
	equal(t, "NEEDS_REVIEW", p.text(`SELECT status FROM withdrawals WHERE id = $1`, id))
	m.requireBalances("40", "60")
	equal(t, http.StatusOK, p.superPost("/withdrawals/"+id+"/fail", `{"reason":" never mined "}`))
	equal(t, "FAILED/never mined", p.text(`SELECT status || '/' || failure_reason FROM withdrawals WHERE id = $1`, id))
	m.requireBalances("100", "0")
}

// The same three people trade at two brokers; each broker shows only its own names, or the external id.
func TestPG_MemberNamesStayInTheirTenant(t *testing.T) {
	p := newPgEnv(t)
	var users [3]uint
	for i := range users {
		p.scan(&users[i], `INSERT INTO users (name, email) VALUES ('Shared', $1) RETURNING id`, uuid.NewString()+"@pg.test")
	}
	linked := time.Now().UTC().Add(-48 * time.Hour)
	seed := func(names [3]string) (ms [3]*pgMember) {
		ms[0] = p.member("1")
		ms[1] = ms[0].child("F1", linked)
		ms[2] = ms[1].child("F2", linked)
		for i, m := range ms {
			m.userID = users[i]
			p.exec(`UPDATE tenant_users SET user_id = $2, display_name = $3 WHERE id = $1`, m.id, users[i], names[i])
		}
		p.exec(`INSERT INTO commission_agreements (tenant_id, parent_tenant_user_id, child_tenant_user_id, rate, effective_from, created_by)
			VALUES ($1, $2, $3, 70, $4, $2), ($1, $3, NULL, 40, $4, $3)`, ms[0].tenant, ms[0].id, ms[1].id, linked)
		ms[2].trade("t1", "1", time.Now().UTC().Add(-time.Hour))
		return ms
	}
	alpha, beta := [3]string{"Alpha Zero", "Alpha One", "Alpha Two"}, [3]string{"Beta Zero", "", "Beta Two"}
	a, b := seed(alpha), seed(beta)
	beta[1] = b[1].id.String()
	for _, tc := range []struct {
		ms     [3]*pgMember
		names  [3]string
		hidden string
	}{{a, alpha, "Beta"}, {b, beta, "Alpha"}} {
		f0, f1 := tc.ms[0], tc.ms[1]
		for _, r := range []struct {
			viewer *pgMember
			path   string
			shown  []string
		}{
			{f0, "/tree/" + f0.path(), []string{`"user_name":"` + tc.names[1]}},
			{f1, "/tree/" + f1.path(), []string{`"user_name":"` + tc.names[2]}},
			{f0, "/trades/t1", []string{`"name":"` + tc.names[0], `"name":"` + tc.names[1], `"name":"` + tc.names[2]}},
			{f0, "/analytics/overview", []string{`"name":"` + tc.names[1]}},
			{f1, "/analytics/overview", []string{`"name":"` + tc.names[2]}},
		} {
			code, body := p.do(r.viewer.token(), http.MethodGet, r.path, "")
			equal(t, http.StatusOK, code, r.path, body)
			for _, name := range r.shown {
				contains(t, body, name)
			}
			if strings.Contains(body, tc.hidden) || strings.Contains(body, "Shared") {
				t.Fatal("another tenant's name on", r.path, body)
			}
		}
	}
}

func TestPG_PayoutRequestCarriesTheRequestID(t *testing.T) {
	p := newPgEnv(t)
	sent := func(m *pgMember) string {
		return p.text(`SELECT COALESCE(string_agg(request_id, ','), '') FROM outbox_messages WHERE service = 'wallet-svc' AND key = $1`, m.id.String())
	}

	manual := p.member("50")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/wallet/withdrawals/request", strings.NewReader(fmt.Sprintf(
		`{"tenant_id":%q,"tenant_user_id":%q,"user_wallet_id":%q,"amount":"10","idempotency_key":"k"}`, manual.tenant, manual.id, manual.payout)))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	req.Header.Set("Authorization", "Bearer "+manual.token())
	req.Header.Set(echo.HeaderXRequestID, "req-http")
	rec := httptest.NewRecorder()
	p.e.ServeHTTP(rec, req)
	equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	equal(t, "req-http", sent(manual))

	auto := p.member("50")
	auto.enableAuto("20")
	p.run()
	if id := sent(auto); !strings.HasPrefix(id, "auto-") {
		t.Fatalf("automatic withdrawal has request ID %q, want one of its own", id)
	}
}
