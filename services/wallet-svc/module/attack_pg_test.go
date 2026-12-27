//go:build pgintegration

package module

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/featureflag"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

// account seeds a trading account; a nil owner means the broker has not matched it to a member.
func (p *pgEnv) account(tenant uuid.UUID, owner *uuid.UUID) uuid.UUID {
	p.t.Helper()
	id := uuid.New()
	p.exec(`INSERT INTO trading_accounts (id, tenant_id, tenant_user_id, account_number) VALUES ($1, $2, $3, $4)`, id, tenant, owner, id.String()[:12])
	return id
}

func ingestBody(tenant uuid.UUID, member string, account uuid.UUID, ticket string) string {
	return fmt.Sprintf(`{"tenant_id":%q,"tenant_user_id":%q,"trading_account_id":%q,"external_transaction_id":%q,"symbol":"XAUUSD","lots":"1","close_time":%q,"rebate_amount":"1000","rebate_currency":"USD"}`,
		tenant, member, account, ticket, time.Now().UTC().Format(time.RFC3339))
}

func TestPG_OperatorCannotInventTrades(t *testing.T) {
	p := newPgEnv(t)
	m, victim := p.member("150"), p.member("1")
	op := p.admin("OPERATOR", m.tenant)
	own, foreign, unowned := p.account(m.tenant, &m.id), p.account(victim.tenant, &victim.id), p.account(m.tenant, nil)

	for _, account := range []uuid.UUID{foreign, own} {
		code, body := p.call(op, http.MethodPost, "/trades/ingest", ingestBody(m.tenant, m.id.String(), account, "fake"))
		equal(t, http.StatusForbidden, code, body)
	}
	code, body := p.call(op, http.MethodPost, "/trades/clawback", fmt.Sprintf(
		`{"tenant_id":%q,"external_transaction_id":"cb","original_external_transaction_id":"fake","recall_amount":"1","currency":"USD"}`, m.tenant))
	equal(t, http.StatusForbidden, code, body)

	// A super admin still cannot use an account of another tenant or name someone other than its owner.
	stranger := m.child("F1", time.Now().Add(-time.Hour))
	for name, b := range map[string]string{
		"foreign account":          ingestBody(m.tenant, m.id.String(), foreign, "x1"),
		"foreign account, unowned": ingestBody(m.tenant, "", foreign, "x2"),
		"unknown account":          ingestBody(m.tenant, "", uuid.New(), "x3"),
		"not the owner":            ingestBody(m.tenant, stranger.id.String(), own, "x4"),
		"unowned account":          ingestBody(m.tenant, m.id.String(), unowned, "x5"),
		"owner left out":           ingestBody(m.tenant, "", stranger.id, "x6"),
	} {
		code, body := p.call(p.super, http.MethodPost, "/trades/ingest", b)
		equal(t, http.StatusBadRequest, code, name, body)
	}
	equal(t, 0, p.count(`SELECT COUNT(*) FROM transactions WHERE tenant_id = $1`, m.tenant))
	m.requireBalances("150", "0")

	code, body = p.call(p.super, http.MethodPost, "/trades/ingest", ingestBody(m.tenant, m.id.String(), own, "real"))
	equal(t, http.StatusOK, code, body)
	code, body = p.call(p.super, http.MethodPost, "/trades/ingest", ingestBody(m.tenant, "", unowned, "real-unowned"))
	equal(t, http.StatusOK, code, body)
	m.requireBalances("150", "0")
	equal(t, "2000", m.held())
}

func TestPG_BrokerEventsKeepWorkingAndMismatchesAreDropped(t *testing.T) {
	p := newPgEnv(t)
	f0, victim := p.member("1"), p.member("1")
	f1 := f0.child("F1", time.Now().Add(-time.Hour))
	w := p.tradeWorker()
	deliver := func(ticket string, member *uuid.UUID, account uuid.UUID) {
		t.Helper()
		raw, err := json.Marshal(contracts.RebateEvent{
			SchemaVersion: contracts.CurrentSchemaVersion, Type: contracts.RebateEventTrade, TenantID: f0.tenant,
			Trade: &contracts.TradeClosed{TenantUserID: member, TradingAccountID: account, AccountNumber: "1", Ticket: ticket, Symbol: "XAUUSD",
				Lots: decimal.NewFromInt(1), CloseTime: time.Now().UTC(), RebateAmount: decimal.NewFromInt(100), RebateCurrency: "USD"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := w.Handle(context.Background(), ticket, raw); err != nil {
			t.Fatal(ticket, "must never block the queue:", err)
		}
	}
	unowned := p.account(f0.tenant, nil)
	deliver("unowned", nil, unowned)
	deliver("owned", &f1.id, f1.id)
	deliver("wrong-tenant", &f1.id, p.account(victim.tenant, &victim.id))
	deliver("wrong-member", &f1.id, p.account(f0.tenant, &f0.id))
	// The owner logged in after the broker built the event: the F0 keeps 100%, as when the event was built.
	p.exec(`UPDATE trading_accounts SET tenant_user_id = $2 WHERE id = $1`, unowned, f1.id)
	deliver("claimed-later", nil, unowned)
	deliver("after-claim", &f1.id, unowned)
	equal(t, "after-claim,claimed-later,owned,unowned", p.text(
		`SELECT string_agg(external_transaction_id, ',' ORDER BY external_transaction_id) FROM transactions WHERE tenant_id = $1`, f0.tenant))
	f0.requireBalances("1", "0")
	equal(t, "400", f0.held())
	equal(t, "wrong-member,wrong-tenant", p.text(
		`SELECT string_agg(ref, ',' ORDER BY ref) FROM ingest_failures WHERE tenant_id = $1 AND source = 'WALLET' AND status = 'OPEN'`, f0.tenant))
}

func TestPG_OperatorCannotPlantMembers(t *testing.T) {
	p := newPgEnv(t)
	victim := p.member("1")
	tenant := uuid.New()
	p.exec(`INSERT INTO tenants (id, code, name) VALUES ($1, $2, 'pg')`, tenant, tenant.String())
	op := p.admin("OPERATOR", tenant)
	const noSuchUser = 2000000000

	for _, path := range []string{"/tree/f0", "/tree/register-trader"} {
		var bodies []string
		for _, user := range []uint{victim.userID, noSuchUser} {
			code, body := p.call(op, http.MethodPost, path, fmt.Sprintf(`{"tenant_id":%q,"user_id":%d,"external_uuid":"made-up","referral_code":"EVIL"}`, tenant, user))
			equal(t, http.StatusForbidden, code, body)
			bodies = append(bodies, body)
		}
		equal(t, bodies[0], bodies[1], "the answer must not reveal whether a user id exists")
	}
	equal(t, 0, p.count(`SELECT COUNT(*) FROM tenant_users WHERE tenant_id = $1`, tenant))

	// The admin form promotes a member who signed in through the broker; no external_uuid is sent.
	p.exec(`INSERT INTO tenant_users (tenant_id, user_id, external_user_uuid, role) VALUES ($1, $2, 'sso-sub', 'F2')`, tenant, victim.userID)
	// The F0 receives every unowned rebate, so an operator may not choose it even among real members.
	promote := fmt.Sprintf(`{"tenant_id":%q,"user_id":%d,"referral_code":"GOOD"}`, tenant, victim.userID)
	code, body := p.call(op, http.MethodPost, "/tree/f0", promote)
	equal(t, http.StatusForbidden, code, body)
	equal(t, 0, p.count(`SELECT COUNT(*) FROM tenant_users WHERE tenant_id = $1 AND role = 'F0'`, tenant))
	code, body = p.call(p.super, http.MethodPost, "/tree/f0", promote)
	equal(t, http.StatusCreated, code, body)

	// Only a super admin may create a membership in advance, and it is audited.
	var newcomer uint
	p.scan(&newcomer, `INSERT INTO users (email) VALUES ($1) RETURNING id`, uuid.NewString()+"@pg.test")
	code, body = p.call(p.super, http.MethodPost, "/tree/register-trader", fmt.Sprintf(`{"tenant_id":%q,"user_id":%d,"external_uuid":"pre"}`, tenant, newcomer))
	equal(t, http.StatusOK, code, body)
	equal(t, 1, p.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE admin_id = $1 AND tenant_id = $2 AND action = 'tree.register_trader'`, p.super, tenant))
}

func (m *pgMember) register(address string) (int, string) {
	return m.p.do(m.token(), http.MethodPost, "/payout-wallets", fmt.Sprintf(`{"tenant_id":%q,"tenant_user_id":%q,"wallet_address":%q}`, m.tenant, m.id, address))
}

func (m *pgMember) verify(wallet, code string) (int, string) {
	return m.p.do(m.token(), http.MethodPost, "/payout-wallets/verify-otp", fmt.Sprintf(
		`{"tenant_id":%q,"tenant_user_id":%q,"user_wallet_id":%q,"otp_code":%q}`, m.tenant, m.id, wallet, code))
}

// ageOtps moves every code of the member into the past, as if the time had gone by.
func (m *pgMember) ageOtps(by string) {
	m.p.exec(`UPDATE wallet_otps o SET created_at = o.created_at - $2::interval FROM user_wallets w WHERE w.id = o.user_wallet_id AND w.tenant_user_id = $1`, m.id, by)
}

func (m *pgMember) otps(what string) int {
	return m.p.count(`SELECT `+what+` FROM wallet_otps o JOIN user_wallets w ON w.id = o.user_wallet_id WHERE w.tenant_user_id = $1`, m.id)
}

func TestPG_OtpGuessesAreLimitedPerMember(t *testing.T) {
	p := newPgEnv(t)
	m := p.member("100")
	attacker := "0x2222222222222222222222222222222222222222"
	register := func() int { code, _ := m.register(attacker); return code }

	codes := parallel(repeat(10, register)...)
	equal(t, 1, tally(codes, http.StatusCreated), codes)
	equal(t, 9, tally(codes, http.StatusTooManyRequests), codes)
	code, _ := m.register("0x3333333333333333333333333333333333333333")
	equal(t, http.StatusTooManyRequests, code, "another address is the same member")
	wallet := p.text(`SELECT id::text FROM user_wallets WHERE tenant_user_id = $1 AND wallet_address = $2`, m.id, attacker)
	guess := func() int { code, _ := m.verify(wallet, "000000"); return code }

	parallel(repeat(20, guess)...)
	equal(t, 5, m.otps("SUM(failed_attempts)"), "one code takes five guesses, even in parallel")
	for range 5 {
		m.ageOtps("2 minutes")
		register()
		parallel(repeat(20, guess)...)
	}
	equal(t, 10, m.otps("SUM(failed_attempts)"), "a fresh code must not reset the guesses")
	equal(t, http.StatusTooManyRequests, guess())
	equal(t, http.StatusTooManyRequests, register())

	// The verified wallet keeps working and a day later the member may try again.
	m.mustWithdraw("20", "k", "PENDING")
	m.ageOtps("24 hours")
	equal(t, http.StatusCreated, register())
}

func TestPG_OtpCodesPerDayAndVerifiedWalletStaysActive(t *testing.T) {
	p := newPgEnv(t)
	m := p.member("100")
	verified := "0x1111111111111111111111111111111111111111"
	sent := 0
	for range 15 {
		code, body := m.register(verified)
		if code == http.StatusCreated {
			sent++
		} else {
			equal(t, http.StatusTooManyRequests, code, body)
		}
		m.ageOtps("61 seconds")
	}
	equal(t, 10, sent)
	equal(t, 10, m.otps("COUNT(*)"))
	equal(t, "ACTIVE", p.text(`SELECT status FROM user_wallets WHERE id = $1`, m.payout), "asking for a new code must not disable a verified wallet")
	m.mustWithdraw("20", "k", "PENDING")
}

func TestPG_AdminsCannotRegisterPayoutWallets(t *testing.T) {
	p := newPgEnv(t)
	m := p.member("10")
	for _, admin := range []uuid.UUID{p.super, p.admin("OPERATOR", m.tenant)} {
		for path, extra := range map[string]string{
			"/payout-wallets":            `"wallet_address":"0x2222222222222222222222222222222222222222"`,
			"/payout-wallets/verify-otp": fmt.Sprintf(`"user_wallet_id":%q,"otp_code":"000000"`, m.payout),
		} {
			code, body := p.call(admin, http.MethodPost, path, fmt.Sprintf(`{"tenant_id":%q,"tenant_user_id":%q,%s}`, m.tenant, m.id, extra))
			equal(t, http.StatusForbidden, code, path, body)
		}
	}
	equal(t, 0, m.otps("COUNT(*)"))
}

// codeOf joins the HTTP status and the machine-readable code.
func codeOf(t *testing.T, status int, body string) string {
	t.Helper()
	var res struct{ Code string }
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatal(err, body)
	}
	return fmt.Sprintf("%d %s", status, res.Code)
}

func TestPG_RefundAfterReviewAsksTheChain(t *testing.T) {
	p := newPgEnv(t)
	m := p.member("100")
	id := uuid.MustParse(m.mustWithdraw("60", "k", "PENDING"))
	p.exec(`UPDATE withdrawals SET status = 'NEEDS_REVIEW', tx_hash = $2 WHERE id = $1`, id, "0x"+strings.Repeat("a", 64))
	op := p.admin("OPERATOR", m.tenant)
	path := "/withdrawals/" + id.String() + "/fail"
	refund := func(admin uuid.UUID, body string) string {
		code, res := p.call(admin, http.MethodPost, path, body)
		return codeOf(t, code, res)
	}
	answer := func(check contracts.ChainCheck, err error) {
		p.refundCheck = func(context.Context, uuid.UUID) (contracts.ChainCheck, error) { return check, err }
	}
	plain, override := `{"reason":"never mined"}`, `{"reason":"checked on BscScan","override_chain_check":true}`

	for _, proven := range []string{contracts.ChainTransferPaid, contracts.ChainTransferCanLand} {
		answer(contracts.ChainCheck{Code: proven, Reason: "x"}, nil)
		equal(t, "409 "+proven, refund(op, plain))
		equal(t, "409 "+proven, refund(p.super, plain))
		equal(t, "409 "+proven, refund(p.super, override), "no override")
	}
	answer(contracts.ChainCheck{Code: contracts.ChainNoPayoutRecord, Reason: "x", Overridable: true}, nil)
	equal(t, "409 payout_record_missing", refund(p.super, plain))
	answer(contracts.ChainCheck{Code: contracts.ChainVaultUnverifiable, Reason: "x", Overridable: true}, nil)
	equal(t, "409 payout_vault_unverifiable", refund(p.super, plain))
	// Not knowing our own payout is no unreadable chain: the transfer may still land.
	answer(contracts.ChainCheck{}, errors.New("db down"))
	equal(t, "503 payout_unreadable", refund(p.super, plain))
	equal(t, "503 payout_unreadable", refund(p.super, override), "no override")
	answer(contracts.ChainCheck{}, fmt.Errorf("%w: rpc down", contracts.ErrChainRead))
	equal(t, "503 chain_unreadable", refund(p.super, plain))
	equal(t, "403 override_needs_super_admin", refund(op, override))
	equal(t, "NEEDS_REVIEW", p.text(`SELECT status FROM withdrawals WHERE id = $1`, id))
	m.requireBalances("40", "60")

	equal(t, "200 ", refund(p.super, override))
	m.requireBalances("100", "0")
	equal(t, 1, p.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE target_id = $1 AND admin_id = $2 AND action = 'withdrawal.fail' AND new_value->>'chain_check' = 'overridden'`, id.String(), p.super))

	second := uuid.MustParse(m.mustWithdraw("60", "k2", "PENDING"))
	p.exec(`UPDATE withdrawals SET status = 'NEEDS_REVIEW', tx_hash = $2 WHERE id = $1`, second, "0x"+strings.Repeat("b", 64))
	path = "/withdrawals/" + second.String() + "/fail"
	p.refundCheck = func(_ context.Context, got uuid.UUID) (contracts.ChainCheck, error) {
		equal(t, second, got)
		return contracts.ChainCheck{}, nil
	}
	equal(t, "200 ", refund(op, plain))
	m.requireBalances("100", "0")

	// Without payout-svc nobody can tell what happened to the transfer.
	unwired := service.NewWalletService(repository.NewTransactionManager(p.db), repository.NewWalletRepository(p.db), repository.NewWithdrawalRepository(p.db),
		repository.NewUserWalletRepository(p.db), nil, nil, nil, database.NewOutboxRepository(p.db),
		service.WithAudit(func(ctx context.Context, e adminaccess.Entry) error { return adminaccess.Record(ctx, p.db, e) }))
	third := uuid.MustParse(m.mustWithdraw("60", "k3", "PENDING"))
	p.exec(`UPDATE withdrawals SET status = 'NEEDS_REVIEW', tx_hash = $2 WHERE id = $1`, third, "0x"+strings.Repeat("c", 64))
	if _, err := unwired.AdminFailWithdrawal(context.Background(), third, "x", p.super, true); !errors.Is(err, service.ErrPayoutUnreadable) {
		t.Fatal(err)
	}
}

func TestPG_F1SeesNoTradesFromBeforeTheLink(t *testing.T) {
	p := newPgEnv(t)
	f0 := p.member("1")
	linked := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second).Add(500 * time.Millisecond)
	f1 := f0.child("F1", linked.Add(-time.Hour))
	f2 := f1.child("F2", linked)
	f2.trade("before", "8", linked.Add(-time.Second))
	f2.trade("at-link", "1", linked.Truncate(time.Second))
	f2.trade("after", "2", linked.Add(time.Hour))
	f1.trade("f1-old", "4", linked.Add(-2*time.Hour))
	for _, ticket := range []string{"before", "after"} {
		code, body := p.call(p.super, http.MethodPost, "/trades/clawback", fmt.Sprintf(
			`{"tenant_id":%q,"external_transaction_id":%q,"original_external_transaction_id":%q,"recall_amount":"500","currency":"USD"}`, f0.tenant, "cb-"+ticket, ticket))
		equal(t, http.StatusOK, code, body)
	}

	type view struct {
		tickets int
		before  int
		lots    string
	}
	for name, tc := range map[string]struct {
		viewer *pgMember
		admin  bool
		want   view
	}{
		"F0":           {f0, false, view{6, http.StatusOK, "15 11"}},
		"F1":           {f1, false, view{4, http.StatusForbidden, "7 3"}},
		"admin, as F1": {f1, true, view{6, http.StatusOK, "15 11"}},
		"trader":       {f2, false, view{5, http.StatusOK, ""}},
		"admin, as F2": {f2, true, view{5, http.StatusOK, ""}},
	} {
		get := func(path string) (int, string) {
			if tc.admin {
				return p.call(p.super, http.MethodGet, path, "")
			}
			return p.do(tc.viewer.token(), http.MethodGet, path, "")
		}
		code, body := get("/trades/" + tc.viewer.path())
		equal(t, http.StatusOK, code, name, body)
		var list struct {
			Data []struct{ Ticket string }
		}
		if err := json.Unmarshal([]byte(body), &list); err != nil {
			t.Fatal(err)
		}
		equal(t, tc.want.tickets, len(list.Data), name, body)
		contains(t, body, fmt.Sprintf(`"total_items":%d`, tc.want.tickets))
		if !tc.admin {
			code, body = get("/trades/before")
			equal(t, tc.want.before, code, name, body)
			code, body = get("/trades/after")
			equal(t, http.StatusOK, code, name, body)
		}
		if tc.want.lots == "" {
			continue
		}
		code, body = get("/tree/" + tc.viewer.path())
		equal(t, http.StatusOK, code, name, body)
		branch, trader := strings.Fields(tc.want.lots)[0], strings.Fields(tc.want.lots)[1]
		contains(t, body, `"total_lots":"`+branch+`"`)
		contains(t, body, `"total_lots":"`+trader+`"`)
	}
}

func TestPG_OperatorsDoNotActForMembers(t *testing.T) {
	p := newPgEnv(t)
	m := p.member("100")
	op := p.admin("OPERATOR", m.tenant)
	member := fmt.Sprintf(`"tenant_id":%q,"tenant_user_id":%q`, m.tenant, m.id)
	for _, r := range []struct{ method, path, body string }{
		{http.MethodPost, "/tree/link", fmt.Sprintf(`{%s,"referral_code":"X"}`, member)},
		{http.MethodPost, "/tree/register-trader", fmt.Sprintf(`{"tenant_id":%q,"user_id":%d,"external_uuid":"x"}`, m.tenant, m.userID)},
		{http.MethodPost, "/agreements/r1", fmt.Sprintf(`{%s,"rate":"10"}`, member)},
		{http.MethodPost, "/agreements/r2", fmt.Sprintf(`{%s,"rate":"10"}`, member)},
		{http.MethodPost, "/withdrawals/request", fmt.Sprintf(`{%s,"user_wallet_id":%q,"amount":"10","idempotency_key":"op"}`, member, m.payout)},
		{http.MethodPut, "/auto-withdraw", fmt.Sprintf(`{%s,"enabled":true,"threshold":"20","user_wallet_id":%q}`, member, m.payout)},
	} {
		code, body := p.call(op, r.method, r.path, r.body)
		equal(t, http.StatusForbidden, code, r.path, body)
		contains(t, body, "super admin access required")
		if code, _ := p.call(p.super, r.method, r.path, r.body); code == http.StatusForbidden || code == http.StatusUnauthorized {
			t.Errorf("%s refuses a super admin with %d", r.path, code)
		}
		if code, _ := p.do(m.token(), r.method, r.path, r.body); code == http.StatusUnauthorized || (code == http.StatusForbidden && r.path != "/tree/register-trader") {
			t.Errorf("%s refuses the member with %d", r.path, code)
		}
	}
	equal(t, 0, p.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE admin_id = $1`, op))
}

func TestPG_CreatorDoesNotApproveTheirWithdrawal(t *testing.T) {
	p := newPgEnv(t)
	m := p.member("1000")
	other := p.admin(adminaccess.RoleSuperAdmin)
	create := func(key string) string {
		code, body := p.call(p.super, http.MethodPost, "/withdrawals/request", fmt.Sprintf(
			`{"tenant_id":%q,"tenant_user_id":%q,"user_wallet_id":%q,"amount":"150","idempotency_key":%q}`, m.tenant, m.id, m.payout, key))
		equal(t, http.StatusCreated, code, body)
		return p.text(`SELECT id::text FROM withdrawals WHERE idempotency_key = $1 AND tenant_user_id = $2`, key, m.id)
	}
	id := create("a")
	code, body := p.call(p.super, http.MethodPost, "/withdrawals/"+id+"/approve", "")
	equal(t, http.StatusForbidden, code, body)
	contains(t, body, "another admin must approve it")
	equal(t, "PENDING_APPROVAL", p.text(`SELECT status FROM withdrawals WHERE id = $1`, id))
	equal(t, 0, m.payoutEvents())
	code, body = p.call(other, http.MethodPost, "/withdrawals/"+id+"/approve", "")
	equal(t, http.StatusOK, code, body)
	equal(t, 1, m.payoutEvents())

	// The creator may still reject it, and approves what the member created.
	equal(t, http.StatusOK, p.superPost("/withdrawals/"+create("b")+"/reject", `{"reason":"mistake"}`))
	equal(t, http.StatusOK, p.superPost("/withdrawals/"+m.mustWithdraw("150", "c", "PENDING_APPROVAL")+"/approve", ""))
}

func TestPG_ConfirmAfterReviewAsksTheChain(t *testing.T) {
	p := newPgEnv(t)
	m := p.member("1000")
	op := p.admin("OPERATOR", m.tenant)
	hash := "0x" + strings.Repeat("a", 64)
	review := func(key string) string {
		id := m.mustWithdraw("40", key, "PENDING")
		p.exec(`UPDATE withdrawals SET status = 'NEEDS_REVIEW' WHERE id = $1`, id)
		return id
	}
	confirm := func(admin uuid.UUID, id, extra string) string {
		code, body := p.call(admin, http.MethodPost, "/withdrawals/"+id+"/confirm", fmt.Sprintf(`{"tx_hash":%q,"block_number":1%s}`, hash, extra))
		return codeOf(t, code, body)
	}
	status := func(id string) string {
		return p.text(`SELECT status || '/' || COALESCE(confirmed_block, 0) FROM withdrawals WHERE id = $1`, id)
	}
	const override = `,"override_chain_check":true`
	answer := func(check contracts.ChainCheck, err error) {
		p.paymentCheck = func(context.Context, uuid.UUID, string) (contracts.ChainCheck, error) { return check, err }
	}

	id := review("a")
	for _, proven := range []string{contracts.ChainTransactionFailed, contracts.ChainTransferCanLand} {
		answer(contracts.ChainCheck{Code: proven, Reason: "x"}, nil)
		equal(t, "409 "+proven, confirm(p.super, id, ""))
		equal(t, "409 "+proven, confirm(p.super, id, override), "no override")
	}
	answer(contracts.ChainCheck{}, errors.New("db down"))
	equal(t, "503 payout_unreadable", confirm(p.super, id, override), "no override")
	answer(contracts.ChainCheck{}, fmt.Errorf("%w: rpc down", contracts.ErrChainRead))
	equal(t, "503 chain_unreadable", confirm(op, id, ""))
	answer(contracts.ChainCheck{Code: contracts.ChainPaymentMismatch, Reason: "it did not pay", Overridable: true, VaultPaid: new(bool)}, nil)
	equal(t, "409 payment_mismatch", confirm(op, id, ""))
	equal(t, "403 override_needs_super_admin", confirm(op, id, override))
	equal(t, "NEEDS_REVIEW/0", status(id))
	m.requireBalances("960", "40")
	equal(t, "200 ", confirm(p.super, id, override))
	equal(t, "CONFIRMED/1", status(id))
	m.requireBalances("960", "0")
	equal(t, 1, p.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE target_id = $1 AND admin_id = $2 AND action = 'withdrawal.confirm' AND new_value->>'chain_check' = 'overridden' AND new_value->>'chain_result' LIKE '%did not pay%' AND new_value->'vault_paid' = 'false'`, id, p.super))

	id = review("b")
	p.paymentCheck = func(_ context.Context, got uuid.UUID, gotHash string) (contracts.ChainCheck, error) {
		equal(t, id+hash, got.String()+gotHash)
		return contracts.ChainCheck{Block: 77}, nil
	}
	equal(t, "200 ", confirm(op, id, ""))
	equal(t, "CONFIRMED/77", status(id), "the chain's block replaces the typed one")
	answer(contracts.ChainCheck{Code: contracts.ChainTransactionNotFound}, nil)
	equal(t, "200 ", confirm(op, id, ""), "a replay changes nothing")
	m.requireBalances("920", "0")
}

func TestPG_AutoWithdrawSetByAnAdminNeedsAnotherApprover(t *testing.T) {
	p := newPgEnv(t)
	other := p.admin(adminaccess.RoleSuperAdmin)
	enable := func(m *pgMember, admin uuid.UUID) {
		code, body := p.call(admin, http.MethodPut, "/auto-withdraw", fmt.Sprintf(
			`{"tenant_id":%q,"tenant_user_id":%q,"enabled":true,"threshold":"50","user_wallet_id":%q}`, m.tenant, m.id, m.payout))
		equal(t, http.StatusOK, code, body)
	}
	byAdmin, byMember, byOther := p.member("150"), p.member("150"), p.member("150")
	enable(byAdmin, p.super)
	enable(byMember, p.super)
	byMember.enableAuto("50") // the member took the setting over
	enable(byOther, p.super)
	enable(byOther, other)
	p.run()
	approve := func(m *pgMember, admin uuid.UUID) string {
		id := p.text(`SELECT id::text FROM withdrawals WHERE tenant_user_id = $1 AND source = 'AUTO' AND status = 'PENDING_APPROVAL'`, m.id)
		code, body := p.call(admin, http.MethodPost, "/withdrawals/"+id+"/approve", "")
		return codeOf(t, code, body)
	}
	// Handing the setting back after the withdrawal exists changes nothing.
	byAdmin.enableAuto("50")
	equal(t, "403 own_withdrawal", approve(byAdmin, p.super))
	equal(t, 0, byAdmin.payoutEvents())
	equal(t, "200 ", approve(byAdmin, other))
	equal(t, "200 ", approve(byMember, p.super))
	equal(t, "403 own_withdrawal", approve(byOther, other))
	equal(t, "200 ", approve(byOther, p.super))

	_, body := byAdmin.p.do(byAdmin.token(), http.MethodGet, "/withdrawals/"+byAdmin.path(), "")
	if strings.Contains(body, "requested_by_admin") {
		t.Fatal("the member must not see which admin acted", body)
	}
}

func TestPG_RefusalsHaveStableCodes(t *testing.T) {
	p := newPgEnv(t)
	m := p.member("500")
	post := func(path, body string) string {
		code, res := p.call(p.super, http.MethodPost, path, body)
		return codeOf(t, code, res)
	}
	equal(t, "404 withdrawal_not_found", post("/withdrawals/"+uuid.NewString()+"/approve", ""))
	id := m.mustWithdraw("150", "k", "PENDING_APPROVAL")
	path := "/withdrawals/" + id
	equal(t, "400 invalid_reason", post(path+"/reject", `{"reason":" "}`))
	equal(t, "409 withdrawal_state_changed", post(path+"/fail", `{"reason":"x"}`))
	equal(t, "409 withdrawal_state_changed", post(path+"/confirm", fmt.Sprintf(`{"tx_hash":"0x%s","block_number":1}`, strings.Repeat("a", 64))))
	equal(t, "409 wallet_not_frozen", post(m.account("unfreeze"), `{"reason":"x"}`))
	equal(t, "200 ", post(m.account("freeze"), `{"reason":"x"}`))
	equal(t, "409 wallet_already_frozen", post(m.account("freeze"), `{"reason":"x"}`))
	equal(t, "422 wallet_frozen", post(path+"/approve", ""))
	equal(t, "200 ", post(m.account("unfreeze"), `{"reason":"x"}`))
	p.exec(`UPDATE tenant_users SET status = 'SUSPENDED' WHERE id = $1`, m.id)
	equal(t, "422 member_suspended", post(path+"/approve", ""))
	p.exec(`UPDATE tenant_users SET status = 'ACTIVE' WHERE id = $1`, m.id)
	p.flag(featureflag.Withdrawals, false)
	equal(t, "422 withdrawals_disabled", post(path+"/approve", ""))
	p.flag(featureflag.Withdrawals, true)
	p.vaultMax.Store(100)
	equal(t, "422 above_max_amount", post(path+"/approve", ""))
	p.vaultMax.Store(200)
	equal(t, "200 ", post(path+"/reject", `{"reason":"x"}`))
	equal(t, "409 withdrawal_state_changed", post(path+"/approve", ""))

	adjust := func(amount, key string) string {
		return post(m.account("adjust"), fmt.Sprintf(`{"amount":%q,"reason":"x","idempotency_key":%q}`, amount, key))
	}
	equal(t, "422 balance_below_zero", adjust("-501", "a"))
	equal(t, "400 invalid_adjustment", adjust("0", "a"))
	equal(t, "400 invalid_idempotency_key", adjust("1", ""))
	equal(t, "200 ", adjust("1", "a"))
	equal(t, "409 idempotency_key_conflict", adjust("2", "a"))
}

func TestPG_CentAccountTradeDetailIsInUSD(t *testing.T) {
	p := newPgEnv(t)
	f0 := p.member("1")
	linked := time.Now().UTC().Add(-48 * time.Hour)
	f1 := f0.child("F1", linked)
	f2 := f1.child("F2", linked)
	f2.trade("make-account", "1", linked.Add(time.Hour))
	code, body := p.call(p.super, http.MethodPost, "/trades/ingest", fmt.Sprintf(
		`{"tenant_id":%q,"tenant_user_id":%q,"trading_account_id":%q,"external_transaction_id":"cent","symbol":"XAUUSD","lots":"1","close_time":%q,"rebate_amount":"500","rebate_currency":"USC"}`,
		f2.tenant, f2.id, f2.id, linked.Add(time.Hour).Format(time.RFC3339)))
	equal(t, http.StatusOK, code, body)
	for _, viewer := range []*pgMember{f0, f1, f2} {
		code, body := p.do(viewer.token(), http.MethodGet, "/trades/"+viewer.path()+"/cent", "")
		equal(t, http.StatusOK, code, body)
		contains(t, body, `"currency":"USD"`)
		for _, leak := range []string{"USC", `"500"`} {
			if strings.Contains(body, leak) {
				t.Fatalf("%s in %s", leak, body)
			}
		}
	}
	_, body = p.do(f0.token(), http.MethodGet, "/trades/"+f0.path()+"/cent", "")
	contains(t, body, `"commission":"5"`)
}

func TestPG_MembersSeeTheirOwnBroker(t *testing.T) {
	// The server env may describe one broker, but every tenant has its own.
	t.Setenv("BROKER_NAME", "Wrong Broker")
	t.Setenv("BROKER_CODE", "wrong")
	t.Setenv("BROKER_URL", "https://wrong.example")
	p := newPgEnv(t)
	for _, name := range []string{"Alpha Markets", "Beta FX"} {
		m := p.member("1").child("F1", time.Now().UTC().Add(-48*time.Hour))
		p.exec(`UPDATE tenants SET name = $2 WHERE id = $1`, m.tenant, name)
		m.trade("same-ticket", "1", time.Now().UTC().Add(-time.Hour))
		code, detail := p.do(m.token(), http.MethodGet, "/trades/"+m.path()+"/same-ticket", "")
		equal(t, http.StatusOK, code, detail)
		contains(t, detail, fmt.Sprintf(`"broker":%q`, name))
		code, overview := p.do(m.token(), http.MethodGet, "/analytics/overview/"+m.path(), "")
		equal(t, http.StatusOK, code, overview)
		contains(t, overview, fmt.Sprintf(`"exchange":%q`, name))
		contains(t, overview, "--color-"+m.tenant.String())
		for _, body := range []string{detail, overview} {
			for _, leak := range []string{"brokerUrl", "Zentrix Exchange", "Wrong", "wrong"} {
				if strings.Contains(body, leak) {
					t.Fatalf("%s in %s", leak, body)
				}
			}
		}
	}
}

func TestPG_ClawbackReasonIsNeverInvented(t *testing.T) {
	p := newPgEnv(t)
	f0 := p.member("1")
	linked := time.Now().UTC().Add(-48 * time.Hour)
	f1 := f0.child("F1", linked)
	f2 := f1.child("F2", linked)
	f2.trade("recalled", "1", linked.Add(time.Hour))
	code, body := p.call(p.super, http.MethodPost, "/trades/clawback", fmt.Sprintf(
		`{"tenant_id":%q,"external_transaction_id":"cb","original_external_transaction_id":"recalled","recall_amount":"4","currency":"USD"}`, f2.tenant))
	equal(t, http.StatusOK, code, body)
	for _, viewer := range []*pgMember{f0, f1, f2} {
		_, detail := p.do(viewer.token(), http.MethodGet, "/trades/"+viewer.path()+"/recalled", "")
		contains(t, detail, `"reference":"cb"`)
		contains(t, detail, `"reason":""`)
		_, overview := p.do(viewer.token(), http.MethodGet, "/analytics/overview/"+viewer.path(), "")
		contains(t, overview, `"clawback-cb"`)
	}
}

func TestPG_OverviewShowsTheLastReceivedRecall(t *testing.T) {
	p := newPgEnv(t)
	linked := time.Now().UTC().AddDate(0, 0, -20)
	f0 := p.member("1")
	f1 := f0.child("F1", linked)
	f2 := f1.child("F2", linked)
	other := f0.child("F1", linked)
	f2.trade("older", "1", linked.Add(time.Hour))
	f2.trade("newer", "1", linked.Add(2*time.Hour))
	// The recalled trades are far behind the latest ones by close time.
	p.exec(`INSERT INTO transactions (tenant_id, tenant_user_id, trading_account_id, external_transaction_id, symbol, lots, close_time, rebate_amount, rebate_usd, status)
		SELECT $1, $2, $2, 'bulk-' || i, 'X', 1, $3, 0, 0, 'PROCESSED' FROM generate_series(1, 150) i`, f0.tenant, f2.id, linked.Add(3*time.Hour))
	overview := func(m *pgMember) string {
		t.Helper()
		code, body := p.do(m.token(), http.MethodGet, "/analytics/overview/"+m.path(), "")
		equal(t, http.StatusOK, code, body)
		return body
	}
	// The second recall is of the older trade, so it is the latest only by the time it was received.
	for _, trade := range []string{"newer", "older"} {
		code, body := p.call(p.super, http.MethodPost, "/trades/clawback", fmt.Sprintf(
			`{"tenant_id":%q,"external_transaction_id":"cb-%s","original_external_transaction_id":%q,"recall_amount":"4","currency":"USD"}`, f2.tenant, trade, trade))
		equal(t, http.StatusOK, code, body)
		for _, viewer := range []*pgMember{f0, f1, f2} {
			contains(t, overview(viewer), `"clawback-cb-`+trade+`"`)
		}
	}
	if body := overview(other); strings.Contains(body, `"clawback-`) {
		t.Fatalf("another branch sees the recall: %s", body)
	}
}

func (p *pgEnv) deal(parent *pgMember, child *uuid.UUID, rate string, from time.Time) {
	p.t.Helper()
	p.exec(`INSERT INTO commission_agreements (tenant_id, parent_tenant_user_id, child_tenant_user_id, rate, effective_from, created_by) VALUES ($1, $2, $3, $4::text::numeric, $5, $2)`,
		parent.tenant, parent.id, child, rate, from)
}

func TestPG_OverviewShowsOnlyRealFigures(t *testing.T) {
	p := newPgEnv(t)
	now := time.Now().UTC()
	linked := now.AddDate(0, 0, -20)
	f0 := p.member("1")
	f1 := f0.child("F1", now.AddDate(0, 0, -50))
	f2 := f1.child("F2", linked)
	overview := func(m *pgMember) (out struct {
		Metrics map[string]any
		Split   struct{ SampleTicket, R2Rate *string }
		Agents  []struct{ R1Rate *string } `json:"topAgents"`
		Actions []struct {
			Kind            string
			LinkedThisMonth *int
		}
	}) {
		t.Helper()
		code, body := p.do(m.token(), http.MethodGet, "/analytics/overview/"+m.path(), "")
		equal(t, http.StatusOK, code, body)
		res := struct{ Data any }{&out}
		if err := json.Unmarshal([]byte(body), &res); err != nil {
			t.Fatal(err, body)
		}
		return out
	}
	show := func(s *string) string {
		if s == nil {
			return "none"
		}
		return *s
	}

	f2.trade("before-link", "64", linked.Add(-time.Hour))
	a, b := overview(f0), overview(f1)
	equal(t, "none none before-link none", show(a.Agents[0].R1Rate)+" "+show(a.Split.R2Rate)+" "+show(a.Split.SampleTicket)+" "+show(b.Split.R2Rate), "no deal yet")
	equal(t, "none", show(b.Split.SampleTicket), "the F1 may not open a trade from before the link")

	// A deal of 0% is real, and one that starts tomorrow is not in force.
	p.deal(f0, &f1.id, "0", now.Add(-time.Hour))
	p.deal(f0, &f1.id, "90", now.Add(24*time.Hour))
	p.deal(f1, nil, "0", now.Add(-time.Hour))
	f2.trade("after-link", "1", linked.Add(time.Hour))
	a, b = overview(f0), overview(f1)
	equal(t, "0 after-link 0 after-link", show(a.Agents[0].R1Rate)+" "+show(a.Split.SampleTicket)+" "+show(b.Split.R2Rate)+" "+show(b.Split.SampleTicket))

	// More trades than one page of the list, and one that is older than the period.
	p.exec(`INSERT INTO transactions (tenant_id, tenant_user_id, trading_account_id, external_transaction_id, symbol, lots, close_time, rebate_amount, rebate_usd, status)
		SELECT $1, $2, $2, 'bulk-' || i, 'X', 1, $3, 0, 0, 'PROCESSED' FROM generate_series(1, 150) i`, f0.tenant, f2.id, linked.Add(2*time.Hour))
	f1.trade("old", "500", now.AddDate(0, 0, -31))
	for name, tc := range map[string]struct {
		m    *pgMember
		want string
	}{"F0": {f0, "215"}, "F1": {f1, "151"}, "F2": {f2, "215"}} {
		equal(t, tc.want, fmt.Sprint(overview(tc.m).Metrics["totalVolume"]), name)
	}

	p.exec(`UPDATE tenant_users SET linked_at = $2 WHERE id = $1`, f2.id, now.AddDate(0, -2, 0))
	f1.child("F2", now)
	for _, action := range overview(f1).Actions {
		if action.Kind == "invite" && (action.LinkedThisMonth == nil || *action.LinkedThisMonth != 1) {
			t.Fatal("linked this month", action.LinkedThisMonth)
		}
	}
}

func TestPG_TreeIncomeIsForTheF0Only(t *testing.T) {
	p := newPgEnv(t)
	linked := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second).Add(500 * time.Millisecond)
	f0 := p.member("1")
	f1 := f0.child("F1", linked.Add(-time.Hour))
	f2 := f1.child("F2", linked)
	idle := f0.child("F1", linked)
	loose := f0.child("F2", linked)
	p.exec(`UPDATE tenant_users SET parent_tenant_user_id = NULL, linked_at = NULL, tree_path = '' WHERE id = $1`, loose.id)
	p.deal(f0, &f1.id, "70", linked.Add(-time.Hour))
	p.deal(f1, nil, "40", linked.Add(-time.Hour))
	f2.trade("before", "1", linked.Add(-time.Second))
	f2.trade("at-link", "1", linked.Truncate(time.Second))
	f2.trade("after", "1", linked.Add(time.Hour))
	f1.trade("f1-before", "1", linked.Add(-2*time.Hour))
	f1.trade("f1-own", "1", linked)
	loose.trade("loose", "1", linked)
	for ticket, amount := range map[string]string{"after": "333.333333", "before": "500", "loose": "100"} {
		code, body := p.call(p.super, http.MethodPost, "/trades/clawback", fmt.Sprintf(
			`{"tenant_id":%q,"external_transaction_id":%q,"original_external_transaction_id":%q,"recall_amount":%q,"currency":"USD"}`, f0.tenant, "cb-"+ticket, ticket, amount))
		equal(t, http.StatusOK, code, body)
	}
	p.exec(`INSERT INTO transactions (tenant_id, tenant_user_id, trading_account_id, external_transaction_id, symbol, close_time, rebate_amount, rebate_usd)
		VALUES ($1, $2, $2, 'pending', 'X', NOW(), 1000, 1000)`, f0.tenant, f2.id)

	// Everyone's POSTED shares on the branch's trades since the link.
	shares := func(only string) string {
		return p.text(`SELECT trim_scale(SUM(ct.commission_amount))::text FROM commission_transactions ct JOIN transactions t ON t.id = ct.transaction_id
			WHERE t.tenant_id = $1 AND ct.status = 'POSTED' AND t.external_transaction_id IN ('at-link', 'after', 'cb-after', 'f1-own') AND ct.role LIKE $2`, f0.tenant, only)
	}
	equal(t, "2666.666667", shares("%"))

	type node struct {
		ID               uuid.UUID
		BranchRebate     *decimal.Decimal `json:"branch_rebate"`
		ViewerCommission *decimal.Decimal `json:"viewer_commission"`
	}
	f0Token := func() (int, string) { return p.do(f0.token(), http.MethodGet, "/tree/"+f0.path(), "") }
	asAdmin := func(admin uuid.UUID) func() (int, string) {
		return func() (int, string) { return p.call(admin, http.MethodGet, "/tree/"+f0.path(), "") }
	}
	for name, get := range map[string]func() (int, string){"F0": f0Token, "super admin": asAdmin(p.super), "operator": asAdmin(p.admin("OPERATOR", f0.tenant))} {
		code, body := get()
		equal(t, http.StatusOK, code, name, body)
		var res struct {
			Data struct{ Downlines, Unlinked []node }
		}
		if err := json.Unmarshal([]byte(body), &res); err != nil {
			t.Fatal(err)
		}
		got := map[uuid.UUID]string{}
		for _, n := range append(res.Data.Downlines, res.Data.Unlinked...) {
			got[n.ID] = "none"
			if n.ViewerCommission != nil {
				got[n.ID] = n.ViewerCommission.String()
			}
			if n.BranchRebate != nil {
				got[n.ID] = n.BranchRebate.String() + " " + got[n.ID]
			}
		}
		equal(t, shares("%")+" "+shares("F0"), got[f1.id], name)
		equal(t, "0 0", got[idle.id], name)
		equal(t, "none", got[f2.id], name)
		equal(t, "900", got[loose.id], name)
	}

	code, body := p.call(p.admin("OPERATOR", p.member("1").tenant), http.MethodGet, "/tree/"+f0.path(), "")
	equal(t, http.StatusForbidden, code, body)
	for name, get := range map[string]func() (int, string){
		"F1":           func() (int, string) { return p.do(f1.token(), http.MethodGet, "/tree/"+f1.path(), "") },
		"F1 on the F0": func() (int, string) { return p.do(f1.token(), http.MethodGet, "/tree/"+f0.path(), "") },
		"F2":           func() (int, string) { return p.do(f2.token(), http.MethodGet, "/tree/"+f2.path(), "") },
		"F2 on the F0": func() (int, string) { return p.do(f2.token(), http.MethodGet, "/tree/"+f0.path(), "") },
		"F2, me":       func() (int, string) { return p.do(f2.token(), http.MethodGet, "/tree/me", "") },
	} {
		code, body := get()
		if name == "F1" {
			equal(t, http.StatusOK, code, body)
		}
		if strings.Contains(body, "branch_rebate") || strings.Contains(body, "viewer_commission") {
			t.Errorf("%s sees the F0's income: %s", name, body)
		}
	}
}
