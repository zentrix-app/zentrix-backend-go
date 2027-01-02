//go:build pgintegration

package module

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/featureflag"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

func yesterday() time.Time { return time.Now().UTC().Add(-24 * time.Hour) }

func (m *pgMember) held() string {
	return m.p.text(`SELECT COALESCE((SELECT trim_scale(held_balance)::text FROM wallet_accounts WHERE tenant_user_id = $1), '0')`, m.id)
}

// requireHeldInvariant is the rule of migration 000033 for every member of the tenant.
func (p *pgEnv) requireHeldInvariant(tenant uuid.UUID) {
	p.t.Helper()
	equal(p.t, 0, p.count(`
		SELECT COUNT(*) FROM tenant_users u
		LEFT JOIN wallet_accounts w ON w.tenant_user_id = u.id
		WHERE u.tenant_id = $1 AND COALESCE(w.held_balance, 0) <>
			(SELECT COALESCE(SUM(commission_amount), 0) FROM commission_transactions WHERE beneficiary_tenant_user_id = u.id AND held)`, tenant), "held invariant")
	equal(p.t, 0, p.count(`
		SELECT COUNT(*) FROM wallet_accounts w WHERE w.tenant_id = $1 AND (w.available_balance, w.held_balance) <>
			(SELECT COALESCE(SUM(available_after - available_before), 0), COALESCE(SUM(held_after - held_before), 0) FROM wallet_ledgers WHERE wallet_account_id = w.id)`, tenant), "ledger sums")
	equal(p.t, 0, p.count(`
		SELECT COUNT(*) FROM commission_transactions c JOIN transactions t ON t.id = c.transaction_id JOIN broker_settlements s ON s.id = t.settlement_id
		WHERE s.tenant_id = $1 AND s.status = 'RELEASED' AND c.held`, tenant), "held commission of a released settlement")
}

func (f0 *pgMember) requireMoney(stage string, members []*pgMember, want ...string) {
	f0.p.t.Helper()
	for i, m := range members {
		equal(f0.p.t, want[i], m.balance()+"/"+m.held(), stage, "member", i)
	}
	f0.p.requireHeldInvariant(f0.tenant)
}

type settlement struct {
	ID             string
	Status         string
	ExpectedUsd    string `json:"expected_usd"`
	PaidUsd        string `json:"paid_usd"`
	CarriedUsd     string `json:"carried_usd"`
	OutstandingUsd string `json:"outstanding_usd"`
	TradeCount     int    `json:"trade_count"`
	ClawbackCount  int    `json:"clawback_count"`
	Payments       []struct{ ID, Reference string }
}

func (p *pgEnv) decodeSettlement(body string) settlement {
	p.t.Helper()
	var res struct{ Data settlement }
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		p.t.Fatal(err, body)
	}
	return res.Data
}

func (m *pgMember) createSettlement(day time.Time) (int, string) {
	return m.p.call(m.p.super, http.MethodPost, "/settlements", fmt.Sprintf(`{"tenant_id":%q,"cutoff_date":%q}`, m.tenant, day.Format(time.DateOnly)))
}

// settlement creates one up to and including yesterday.
func (m *pgMember) settlement() settlement {
	m.p.t.Helper()
	code, body := m.createSettlement(yesterday())
	equal(m.p.t, http.StatusCreated, code, body)
	return m.p.decodeSettlement(body)
}

func (p *pgEnv) pay(id, amount, reference string) (int, string) {
	return p.call(p.super, http.MethodPost, "/settlements/"+id+"/payments", fmt.Sprintf(
		`{"amount_usd":%q,"reference":%q,"paid_at":%q}`, amount, reference, time.Now().UTC().Format(time.RFC3339)))
}

func (p *pgEnv) release(id string) (int, string) {
	return p.call(p.super, http.MethodPost, "/settlements/"+id+"/release", "{}")
}

// approve pays the settlement and then releases it.
func (p *pgEnv) approve(id, amount, reference string) settlement {
	p.t.Helper()
	code, body := p.pay(id, amount, reference)
	equal(p.t, http.StatusOK, code, body)
	equal(p.t, "OPEN", p.decodeSettlement(body).Status, "a payment alone never releases")
	code, body = p.release(id)
	equal(p.t, http.StatusOK, code, body)
	return p.decodeSettlement(body)
}

// settleAll settles, pays and approves everything up to yesterday, so the commission becomes available.
func (m *pgMember) settleAll(amount string) {
	m.p.t.Helper()
	s := m.settlement()
	equal(m.p.t, "RELEASED", m.p.approve(s.ID, amount, "ref-"+s.ID).Status)
}

func (p *pgEnv) notificationRows(topic, where string, args ...any) int {
	return p.count(`SELECT COUNT(*) FROM (
		SELECT convert_from(payload, 'UTF8')::jsonb AS e FROM outbox_messages WHERE service IN ('wallet-svc-notices', 'wallet-svc-partner') AND topic = '`+topic+`') x WHERE `+where, args...)
}

func (p *pgEnv) partnerEvents(tenant uuid.UUID, kind string) int {
	return p.notificationRows("partner-events", `e->>'tenant_id' = $1::text AND e->>'type' = $2`, tenant.String(), kind)
}

func (m *pgMember) noticeCount(kind contracts.NoticeKind) int {
	return m.p.notificationRows("notification-events", `e->'data'->>'tenant_user_id' = $1::text AND e->'data'->>'kind' = $2`, m.id.String(), string(kind))
}

func TestPG_CommissionWaitsForTheBrokersPayment(t *testing.T) {
	p := newPgEnv(t)
	for i := range 5 {
		f0, f1, f2 := p.branch()
		all := []*pgMember{f0, f1, f2}
		f2.trade("t", "1", yesterday())
		f0.requireMoney("ingested", all, "1/300", "0/420", "0/280")
		code, body := f0.withdraw("10", "early")
		equal(t, http.StatusBadRequest, code, "held money cannot be withdrawn", body)

		s := f0.settlement()
		equal(t, "OPEN 1000 0 1000 1", fmt.Sprint(s.Status, " ", s.ExpectedUsd, " ", s.PaidUsd, " ", s.OutstandingUsd, " ", s.TradeCount))
		code, body = p.release(s.ID)
		equal(t, "409 settlement_underpaid", codeOf(t, code, body))
		code, body = p.pay(s.ID, "1000.01", "too-much")
		equal(t, "422 payment_above_outstanding", codeOf(t, code, body))

		// Two transfers complete the settlement together, each sent several times.
		pay := func(amount, reference string) func() int {
			return func() int { code, _ := p.pay(s.ID, amount, reference); return code }
		}
		codes := parallel(pay("600", "a"), pay("400", "b"), pay("600", "a"), pay("400", "b"), pay("600", "a"))
		equal(t, 2, tally(codes, http.StatusOK), i, codes)
		equal(t, 3, tally(codes, http.StatusConflict), i, codes)
		f0.requireMoney("paid, not approved", all, "1/300", "0/420", "0/280")
		equal(t, 0, f2.noticeCount(contracts.NoticeCommissionReleased))
		approve := func() int { code, _ := p.release(s.ID); return code }
		codes = parallel(approve, approve, approve)
		equal(t, 1, tally(codes, http.StatusOK), i, codes)
		equal(t, 2, tally(codes, http.StatusConflict), i, codes)
		f0.requireMoney("released", all, "301/0", "420/0", "280/0")
		f0.requireBalances("301", "0")
		for _, m := range all {
			equal(t, 1, p.count(`SELECT COUNT(*) FROM wallet_ledgers l JOIN wallet_accounts w ON w.id = l.wallet_account_id
				WHERE w.tenant_user_id = $1 AND l.type = 'COMMISSION_RELEASE' AND l.reference_type = 'SETTLEMENT' AND l.reference_id = $2`, m.id, s.ID))
			equal(t, 1, m.noticeCount(contracts.NoticeCommissionReleased))
		}
		equal(t, 1, p.partnerEvents(f0.tenant, "commission.settled"))
		equal(t, 2, p.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE target_id = $1 AND action = 'settlement.payment'`, s.ID))

		for want, call := range map[string]func() (int, string){
			"409 duplicate_reference": func() (int, string) { return p.pay(s.ID, "1", "a") },
			"409 settlement_not_open": func() (int, string) { return p.pay(s.ID, "1", "c") },
		} {
			code, body = call()
			equal(t, want, codeOf(t, code, body))
		}
		code, body = p.release(s.ID)
		equal(t, "409 settlement_not_open", codeOf(t, code, body))
		code, body = p.call(p.super, http.MethodDelete, "/settlements/"+s.ID, "")
		equal(t, "409 settlement_not_open", codeOf(t, code, body))
	}
}

func TestPG_ParallelFullPaymentsAreTakenOnce(t *testing.T) {
	p := newPgEnv(t)
	for i := range 5 {
		f0, f1, f2 := p.branch()
		f2.trade("t", "1", yesterday())
		s := f0.settlement()
		var fns []func() int
		for n := range 6 {
			fns = append(fns, func() int { code, _ := p.pay(s.ID, "1000", fmt.Sprint("full", n)); return code })
		}
		codes := parallel(fns...)
		equal(t, 1, tally(codes, http.StatusOK), i, codes)
		equal(t, 5, tally(codes, http.StatusUnprocessableEntity), i, codes)
		code, body := p.release(s.ID)
		equal(t, http.StatusOK, code, body)
		f0.requireMoney("released once", []*pgMember{f0, f1, f2}, "301/0", "420/0", "280/0")
	}
}

func TestPG_ClawbackBeforeAndAfterRelease(t *testing.T) {
	p := newPgEnv(t)
	f0, f1, f2 := p.branch()
	all := []*pgMember{f0, f1, f2}
	f2.trade("t1", "1", yesterday())
	mustClaw := func(id, ticket, amount string) {
		t.Helper()
		code, body := f0.clawback(id, ticket, amount, "USD")
		equal(t, http.StatusOK, code, body)
	}

	// Not in a settlement yet, then in an open one: both lower what the broker owes, never the available balance.
	mustClaw("cb1", "t1", "100")
	f0.requireMoney("recalled before the settlement", all, "1/270", "0/378", "0/252")
	s := f0.settlement()
	equal(t, "900 1 1", fmt.Sprint(s.ExpectedUsd, " ", s.TradeCount, " ", s.ClawbackCount))
	code, body := p.pay(s.ID, "700", "part")
	equal(t, http.StatusOK, code, body)
	code, body = p.call(p.super, http.MethodDelete, "/settlements/"+s.ID, "")
	equal(t, "409 settlement_has_payments", codeOf(t, code, body))
	mustClaw("cb2", "t1", "200")
	f0.requireMoney("recalled from the open settlement", all, "1/210", "0/294", "0/196")
	equal(t, s.ID, p.text(`SELECT settlement_id::text FROM transactions WHERE tenant_id = $1 AND external_transaction_id = 'cb2'`, f0.tenant))
	code, body = p.release(s.ID)
	equal(t, http.StatusOK, code, body)
	equal(t, "RELEASED 700 0", fmt.Sprint(p.decodeSettlement(body).Status, " ", p.decodeSettlement(body).ExpectedUsd, " ", p.decodeSettlement(body).OutstandingUsd))
	f0.requireMoney("released", all, "211/0", "294/0", "196/0")

	// Released money is taken back from available, even below zero, and the next settlement nets it.
	code, body = f0.withdraw("100", "w")
	equal(t, http.StatusCreated, code, body)
	mustClaw("cb3", "t1", "700")
	f0.requireMoney("recalled after the release", all, "-99/0", "0/0", "0/0")
	equal(t, "RELEASED", p.text(`SELECT status FROM broker_settlements WHERE id = $1`, s.ID))
	equal(t, 3, f1.noticeCount(contracts.NoticeClawback))

	code, body = f0.createSettlement(yesterday())
	equal(t, "422 nothing_to_settle", codeOf(t, code, body), "the broker is owed money")
	equal(t, 1, p.count(`SELECT COUNT(*) FROM broker_settlements WHERE tenant_id = $1`, f0.tenant))
	equal(t, 1, p.count(`SELECT COUNT(*) FROM transactions WHERE tenant_id = $1 AND settlement_id IS NULL`, f0.tenant), "nothing may change")

	f2.trade("t2", "1", yesterday())
	next := f0.settlement()
	equal(t, "300", next.ExpectedUsd)
	p.approve(next.ID, "300", "rest")
	f0.requireMoney("netted", all, "201/0", "420/0", "280/0")
}

func TestPG_ClawbackRacingSettlement(t *testing.T) {
	p := newPgEnv(t)
	for i := range 15 {
		f0, f1, f2 := p.branch()
		for n := range 4 {
			f2.trade(fmt.Sprint("t", n), "1", yesterday())
		}
		claw := func(id, ticket, amount string) func() int {
			return func() int { code, _ := f0.clawback(id, ticket, amount, "USD"); return code }
		}
		create := func() int { code, _ := f0.createSettlement(yesterday()); return code }
		codes := parallel(claw("a0", "t0", "1000"), create, claw("a1", "t1", "500"), create, claw("a2", "t2", "1"))
		equal(t, 3, tally(codes, http.StatusOK), i, codes)
		equal(t, 1, tally(codes, http.StatusCreated), i, codes)
		equal(t, 1, tally(codes, http.StatusUnprocessableEntity), i, codes)
		p.requireHeldInvariant(f0.tenant)
		equal(t, 0, p.count(`SELECT COUNT(*) FROM transactions c JOIN transactions o ON o.id = c.original_transaction_id
			WHERE c.tenant_id = $1 AND c.settlement_id IS DISTINCT FROM o.settlement_id`, f0.tenant), "a recall of held money stays with its trade")

		id := p.text(`SELECT id::text FROM broker_settlements WHERE tenant_id = $1`, f0.tenant)
		codes = parallel(claw("b1", "t1", "500"), func() int { code, _ := p.pay(id, "2499", "all"); return code }, claw("b2", "t2", "9"), claw("b3", "t3", "90"))
		equal(t, 3, tally([]int{codes[0], codes[2], codes[3]}, http.StatusOK), i, codes)
		p.requireHeldInvariant(f0.tenant)
		if codes[1] != http.StatusOK { // a recall went first, so less was outstanding
			equal(t, http.StatusUnprocessableEntity, codes[1])
			code, body := p.pay(id, "1900", "rest")
			equal(t, http.StatusOK, code, body)
		}
		code, body := p.release(id)
		equal(t, http.StatusOK, code, body)
		// 4000 - 1000 - 500 - 1 - 500 - 9 - 90 = 1900, whichever side each recall landed on.
		f0.requireMoney("settled", []*pgMember{f0, f1, f2}, "571/0", "798/0", "532/0")
	}
}

func TestPG_DeletedSettlementRacingClawbackAndLateTrades(t *testing.T) {
	p := newPgEnv(t)
	f0, f1, f2 := p.branch()
	for i := range 10 {
		ticket := fmt.Sprint("t", i)
		f2.trade(ticket, "1", yesterday())
		s := f0.settlement()
		codes := parallel(
			func() int { code, _ := p.call(p.super, http.MethodDelete, "/settlements/"+s.ID, ""); return code },
			func() int { code, _ := f0.clawback("cb"+ticket, ticket, "100", "USD"); return code },
		)
		equal(t, 2, tally(codes, http.StatusOK), i, codes)
		p.requireHeldInvariant(f0.tenant)
	}
	equal(t, 0, p.count(`SELECT COUNT(*) FROM transactions WHERE tenant_id = $1 AND settlement_id IS NOT NULL`, f0.tenant))

	f2.trade("today", "1", time.Now())
	f0.settleAll("9000")
	f0.requireMoney("today's trade waits", []*pgMember{f0, f1, f2}, "2701/300", "3780/420", "2520/280")
	f2.trade("late", "1", yesterday())
	late := f0.settlement()
	equal(t, "1000 1", fmt.Sprint(late.ExpectedUsd, " ", late.TradeCount), "a late trade falls into the next settlement")

	code, body := f0.createSettlement(time.Now())
	equal(t, "422 cutoff_not_past", codeOf(t, code, body))
	code, body = p.pay(uuid.NewString(), "1", "x")
	equal(t, "404 settlement_not_found", codeOf(t, code, body))
}

func TestPG_SubCentSettlementCanBePaid(t *testing.T) {
	p := newPgEnv(t)
	f0, _, f2 := p.branch()
	code, body := f2.ingest("cents", "100.000004", "USD")
	equal(t, http.StatusOK, code, body)
	p.exec(`UPDATE transactions SET close_time = $2 WHERE tenant_id = $1`, f0.tenant, yesterday())
	s := f0.settlement()
	equal(t, "100.000004 100.01", s.ExpectedUsd+" "+s.OutstandingUsd)
	code, body = p.pay(s.ID, "100.001", "three-places")
	equal(t, "400 invalid_payment", codeOf(t, code, body))
	code, body = p.pay(s.ID, "100", "short")
	equal(t, http.StatusOK, code, body)
	equal(t, "OPEN 0.01", p.decodeSettlement(body).Status+" "+p.decodeSettlement(body).OutstandingUsd)
	equal(t, "RELEASED", p.approve(s.ID, "0.01", "last cent").Status)
	p.requireHeldInvariant(f0.tenant)

	op := p.admin("OPERATOR", f0.tenant)
	for _, r := range [][2]string{
		{http.MethodPost, "/settlements"}, {http.MethodPost, "/settlements/" + s.ID + "/payments"}, {http.MethodPost, "/settlements/" + s.ID + "/release"},
		{http.MethodDelete, "/settlements/" + s.ID}, {http.MethodDelete, "/settlements/" + s.ID + "/payments/" + uuid.NewString()},
	} {
		code, body = p.call(op, r[0], r[1], "{}")
		equal(t, http.StatusForbidden, code, r[1], body)
	}
}

func TestPG_CancelRacingApprove(t *testing.T) {
	p := newPgEnv(t)
	for i := range 10 {
		m := p.member("500")
		id := m.mustWithdraw("150", "k", "PENDING_APPROVAL")
		cancel := func() int {
			code, _ := m.p.do(m.token(), http.MethodPost, "/withdrawals/"+id+"/cancel", "")
			return code
		}
		approve := func() int { return p.superPost("/withdrawals/"+id+"/approve", "") }
		codes := parallel(cancel, approve, cancel, approve)
		equal(t, 1, tally(codes, http.StatusOK), i, codes)
		equal(t, 3, tally(codes, http.StatusConflict), i, codes)
		if codes[1] == http.StatusOK || codes[3] == http.StatusOK {
			m.requireBalances("350", "150")
			equal(t, 1, m.payoutEvents())
			continue
		}
		m.requireBalances("500", "0")
		equal(t, 0, m.payoutEvents())
		equal(t, "FAILED canceled_by_member", p.text(`SELECT status || ' ' || failure_reason FROM withdrawals WHERE id = $1`, id))
	}

	m, stranger := p.member("500"), p.member("1")
	id := m.mustWithdraw("150", "k", "PENDING_APPROVAL")
	code, body := p.do(stranger.token(), http.MethodPost, "/withdrawals/"+id+"/cancel", "")
	equal(t, "404 withdrawal_not_found", codeOf(t, code, body))
	small := m.mustWithdraw("50", "small", "PENDING_APPROVAL")
	equal(t, http.StatusOK, p.superPost("/withdrawals/"+small+"/approve", ""))
	code, body = p.do(m.token(), http.MethodPost, "/withdrawals/"+small+"/cancel", "")
	equal(t, "409 withdrawal_state_changed", codeOf(t, code, body), "already handed to payout")
}

func TestPG_OperatorApprovalLimit(t *testing.T) {
	p := newPgEnv(t)
	p.vaultMax.Store(1000)
	m := p.member("2000")
	op := p.admin("OPERATOR", m.tenant)
	above, at := m.mustWithdraw("500.000001", "above", "PENDING_APPROVAL"), m.mustWithdraw("500", "at", "PENDING_APPROVAL")
	approve := func(admin uuid.UUID, id string) string {
		code, body := p.call(admin, http.MethodPost, "/withdrawals/"+id+"/approve", "")
		return codeOf(t, code, body)
	}
	equal(t, "403 above_operator_limit", approve(op, above))
	equal(t, "200 ", approve(op, at))
	equal(t, "200 ", approve(p.super, above))
	_, body := p.call(op, http.MethodGet, "/withdrawals/limits", "")
	contains(t, body, `"operator_approval_max":"500"`)
	_, body = p.do(m.token(), http.MethodGet, "/withdrawals/limits", "")
	if strings.Contains(body, "operator_approval_max") {
		t.Fatal("members must not learn the operator limit:", body)
	}
}

func TestPG_IdentityCheckAndCooldownGateWithdrawals(t *testing.T) {
	p := newPgEnv(t)
	m := p.member("1000")
	waiting := m.mustWithdraw("150", "before", "PENDING_APPROVAL")
	request := func(key string) string {
		code, body := m.withdraw("10", key)
		return codeOf(t, code, body)
	}
	approve := func() string {
		code, body := p.call(p.super, http.MethodPost, "/withdrawals/"+waiting+"/approve", "")
		return codeOf(t, code, body)
	}

	p.flag(featureflag.KYCRequired, true)
	defer p.flag(featureflag.KYCRequired, false)
	equal(t, "422 kyc_required", request("k1"))
	equal(t, "422 kyc_required", approve())
	p.exec(`INSERT INTO kyc_profiles (tenant_user_id, tenant_id, status, full_name_enc, birth_date_enc, country, id_type, id_number_enc)
		VALUES ($1, $2, 'PENDING', 'x', 'x', 'VN', 'PASSPORT', 'x')`, m.id, m.tenant)
	equal(t, "422 kyc_required", request("k2"), "a pending check is no approval")
	m.enableAuto("20")
	p.exec(`UPDATE withdrawals SET status = 'FAILED' WHERE id = $1`, waiting) // the runner waits for withdrawals in flight
	p.run()
	contains(t, p.text(`SELECT last_error FROM auto_withdraw_configs WHERE tenant_user_id = $1`, m.id), service.ErrKYCRequired.Error())
	p.exec(`UPDATE withdrawals SET status = 'PENDING_APPROVAL' WHERE id = $1`, waiting)
	p.exec(`UPDATE kyc_profiles SET status = 'APPROVED' WHERE tenant_user_id = $1`, m.id)

	p.exec(`UPDATE user_wallets SET usable_at = NOW() + INTERVAL '1 hour' WHERE id = $1`, m.payout)
	equal(t, "422 payout_wallet_cooling_down", request("k3"))
	equal(t, "422 payout_wallet_cooling_down", approve())
	equal(t, 0, m.payoutEvents())
	p.exec(`UPDATE user_wallets SET usable_at = NOW() - INTERVAL '1 second' WHERE id = $1`, m.payout)
	p.exec(`UPDATE tenant_users SET contact_email = 'new@broker.test' WHERE id = $1`, m.id)
	equal(t, "200 ", approve())
	equal(t, "new@broker.test", p.text(`SELECT convert_from(payload, 'UTF8')::jsonb->>'recipient_email' FROM outbox_messages WHERE service = 'wallet-svc' AND key = $1`, m.id.String()))
	p.exec(`UPDATE tenant_users SET contact_email = NULL WHERE id = $1`, m.id)
	equal(t, "201 ", request("k4"))
	equal(t, 1, p.count(`SELECT COUNT(*) FROM outbox_messages WHERE service = 'wallet-svc' AND key = $1 AND convert_from(payload, 'UTF8')::jsonb->>'recipient_email' = $2`,
		m.id.String(), m.id.String()+"@pg.test"))
}

func TestPG_RefusedEventsAreKeptAndRetried(t *testing.T) {
	p := newPgEnv(t)
	f0, other := p.member("1"), p.member("1")
	f1 := f0.child("F1", yesterday().Add(-time.Hour))
	w := p.tradeWorker()
	deliver := func(ev contracts.RebateEvent) error {
		t.Helper()
		ev.SchemaVersion, ev.TenantID = contracts.CurrentSchemaVersion, f0.tenant
		raw, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		return w.Handle(context.Background(), "k", raw)
	}
	trade := func(ticket string, account uuid.UUID) contracts.RebateEvent {
		return contracts.RebateEvent{Type: contracts.RebateEventTrade, Trade: &contracts.TradeClosed{
			TenantUserID: &f1.id, TradingAccountID: account, AccountNumber: "1", Ticket: ticket, Symbol: "XAUUSD",
			Lots: decimal.NewFromInt(1), CloseTime: yesterday(), RebateAmount: decimal.NewFromInt(100), RebateCurrency: "USD"}}
	}
	account := p.account(f0.tenant, nil) // the event names f1, the account has no owner yet
	recall := contracts.RebateEvent{Type: contracts.RebateEventClawback, Clawback: &contracts.RebateClawback{
		ClawbackID: "cb", OriginalTicket: "lost", AccountNumber: account.String()[:12], Amount: decimal.NewFromInt(40), Currency: "USD",
		Reason: "SCALPING", StatementDate: yesterday().Format(time.DateOnly)}}

	for range 2 {
		if err := deliver(trade("lost", account)); err != nil {
			t.Fatal("a refused event must not block the account:", err)
		}
	}
	if err := deliver(recall); err != nil {
		t.Fatal("a recall of a refused trade must not block the account:", err)
	}
	if err := deliver(trade("nul\x00", account)); err != nil {
		t.Fatal("an event JSONB cannot hold must not block the account:", err)
	}
	equal(t, 3, p.count(`SELECT COUNT(*) FROM ingest_failures WHERE tenant_id = $1 AND source = 'WALLET' AND status = 'OPEN'`, f0.tenant))
	id := func(ref string) string {
		return p.text(`SELECT id::text FROM ingest_failures WHERE tenant_id = $1 AND ref = $2 ORDER BY created_at DESC LIMIT 1`, f0.tenant, ref)
	}
	lost, cb := id("lost"), id("cb")
	equal(t, 2, p.count(`SELECT attempts FROM ingest_failures WHERE id = $1`, lost))

	op, foreign := p.admin("OPERATOR", f0.tenant), p.admin("OPERATOR", other.tenant)
	act := func(admin uuid.UUID, failure, action, body string) string {
		code, res := p.call(admin, http.MethodPost, "/ingest-failures/"+failure+"/"+action, body)
		return codeOf(t, code, res)
	}
	equal(t, "403 ", act(foreign, lost, "retry", "{}"))
	equal(t, "403 ", act(foreign, lost, "ignore", `{"reason":"x"}`))
	equal(t, "422 still_refused", act(op, lost, "retry", "{}"))
	equal(t, "422 still_refused", act(op, cb, "retry", "{}"), "its trade is still missing")
	equal(t, "OPEN 3", p.text(`SELECT status || ' ' || attempts FROM ingest_failures WHERE id = $1`, lost))
	equal(t, "0", f1.held())

	p.exec(`UPDATE trading_accounts SET tenant_user_id = $2 WHERE id = $1`, account, f1.id)
	codes := parallel(repeat(5, func() int {
		code, _ := p.call(op, http.MethodPost, "/ingest-failures/"+lost+"/retry", "{}")
		return code
	})...)
	equal(t, 1, tally(codes, http.StatusOK), codes)
	equal(t, 4, tally(codes, http.StatusConflict), codes)
	equal(t, "RESOLVED", p.text(`SELECT status FROM ingest_failures WHERE id = $1`, lost))
	equal(t, "RESOLVED", p.text(`SELECT status FROM ingest_failures WHERE id = $1`, cb), "accepting the trade also runs its recall")
	equal(t, "409 ingest_failure_not_open", act(op, cb, "retry", "{}"))
	equal(t, "60", f0.held())
	equal(t, "SCALPING", p.text(`SELECT clawback_reason FROM transactions WHERE tenant_id = $1 AND external_transaction_id = 'cb'`, f0.tenant))
	p.requireHeldInvariant(f0.tenant)

	p.exec(`INSERT INTO ingest_failures (tenant_id, source, kind, ref, payload, reason) VALUES ($1, 'STATEMENT', 'TRADE', 'st', '{}', 'x')`, f0.tenant)
	equal(t, "422 ingest_failure_source", act(op, id("st"), "retry", "{}"))
	equal(t, "400 invalid_reason", act(op, id("st"), "ignore", `{"reason":" "}`))
	equal(t, "200 ", act(op, id("st"), "ignore", `{"reason":"duplicate file"}`))
	equal(t, "409 ingest_failure_not_open", act(op, id("st"), "ignore", `{"reason":"again"}`))
	equal(t, "IGNORED duplicate file", p.text(`SELECT status || ' ' || resolved_note FROM ingest_failures WHERE id = $1`, id("st")))
	equal(t, "404 ingest_failure_not_found", act(op, uuid.NewString(), "retry", "{}"))
}

// A recall whose trade never came, e.g. because broker-svc refused the line, is recorded and must not hold the account up.
func TestPG_RecallBeforeItsTrade(t *testing.T) {
	p := newPgEnv(t)
	f0 := p.member("1")
	account := p.account(f0.tenant, &f0.id)
	w := p.tradeWorker()
	deliver := func(ev contracts.RebateEvent) {
		t.Helper()
		ev.SchemaVersion, ev.TenantID = contracts.CurrentSchemaVersion, f0.tenant
		raw, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.Handle(context.Background(), "k", raw); err != nil {
			t.Fatal("the account's queue is blocked:", err)
		}
	}
	trade := func(ticket string) {
		t.Helper()
		deliver(contracts.RebateEvent{Type: contracts.RebateEventTrade, Trade: &contracts.TradeClosed{
			TenantUserID: &f0.id, TradingAccountID: account, AccountNumber: "1", Ticket: ticket, Symbol: "XAUUSD",
			Lots: decimal.NewFromInt(1), CloseTime: yesterday(), RebateAmount: decimal.NewFromInt(100), RebateCurrency: "USD"}})
	}
	recall := func(id string, amount int64) {
		t.Helper()
		deliver(contracts.RebateEvent{Type: contracts.RebateEventClawback, Clawback: &contracts.RebateClawback{
			ClawbackID: id, OriginalTicket: "missing", AccountNumber: account.String()[:12], Amount: decimal.NewFromInt(amount), Currency: "USD", Reason: "OTHER"}})
	}
	rows := func() string {
		return p.text(`SELECT string_agg(ref || ' ' || status || ' ' || attempts, ', ' ORDER BY ref) FROM ingest_failures WHERE tenant_id = $1`, f0.tenant)
	}

	recall("cb1", 40)
	recall("cb2", 70)
	equal(t, "cb1 OPEN 1, cb2 OPEN 1", rows())
	equal(t, service.ErrOriginalTradeNotFound.Error(), p.text(`SELECT reason FROM ingest_failures WHERE tenant_id = $1 AND ref = 'cb1'`, f0.tenant))
	trade("next")
	equal(t, "100", f0.held(), "later trades credit normally")
	equal(t, "cb1 OPEN 1, cb2 OPEN 1", rows())

	trade("missing")
	equal(t, "160", f0.held(), "the first recall fits, both together are more than the rebate")
	const settled = "cb1 RESOLVED 1, cb2 OPEN 2"
	equal(t, settled, rows())
	contains(t, p.text(`SELECT reason FROM ingest_failures WHERE tenant_id = $1 AND ref = 'cb2'`, f0.tenant), service.ErrClawbackExceedsOriginal.Error())

	trade("missing")
	recall("cb1", 40)
	equal(t, settled, rows(), "a redelivery changes nothing")
	equal(t, "160", f0.held())
	equal(t, 1, p.count(`SELECT COUNT(*) FROM transactions WHERE tenant_id = $1 AND type = 'CLAWBACK'`, f0.tenant))
	p.requireHeldInvariant(f0.tenant)

	// The admin route finds recorded recalls too, and racing deliveries apply one recall once.
	for i := range 10 {
		ticket, id := fmt.Sprint("race", i), fmt.Sprint("race-cb", i)
		event := contracts.RebateEvent{SchemaVersion: contracts.CurrentSchemaVersion, TenantID: f0.tenant, Type: contracts.RebateEventClawback,
			Clawback: &contracts.RebateClawback{ClawbackID: id, OriginalTicket: ticket, AccountNumber: account.String()[:12], Amount: decimal.NewFromInt(10), Currency: "USD"}}
		raw, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		codes := parallel(
			func() int { code, _ := f0.ingestOn(account, ticket); return code },
			func() int {
				if err := w.Handle(context.Background(), "k", raw); err != nil {
					return http.StatusInternalServerError
				}
				return http.StatusOK
			},
		)
		equal(t, 2, tally(codes, http.StatusOK), i, codes)
		equal(t, 1, p.count(`SELECT COUNT(*) FROM transactions WHERE tenant_id = $1 AND external_transaction_id = $2`, f0.tenant, id), i, "recall lost")
		equal(t, 0, p.count(`SELECT COUNT(*) FROM ingest_failures WHERE tenant_id = $1 AND ref = $2 AND status = 'OPEN'`, f0.tenant, id), i)
	}
	p.requireHeldInvariant(f0.tenant)
}

func (p *pgEnv) requireSettlement(s settlement, want string) {
	p.t.Helper()
	equal(p.t, want, fmt.Sprintf("%s expected %s carried %s paid %s outstanding %s", s.Status, s.ExpectedUsd, s.CarriedUsd, s.PaidUsd, s.OutstandingUsd))
}

func TestPG_OverpaidSettlementsCreditTheNextOnce(t *testing.T) {
	p := newPgEnv(t)
	claw := func(f0 *pgMember, id, ticket, amount string) {
		t.Helper()
		code, body := f0.clawback(id, ticket, amount, "USD")
		equal(t, http.StatusOK, code, body)
	}
	release := func(id string) settlement {
		t.Helper()
		code, body := p.release(id)
		equal(t, http.StatusOK, code, body)
		return p.decodeSettlement(body)
	}
	pay := func(id, amount, ref string) settlement {
		t.Helper()
		code, body := p.pay(id, amount, ref)
		equal(t, http.StatusOK, code, body)
		return p.decodeSettlement(body)
	}

	t.Run("expected fell below zero", func(t *testing.T) {
		f0, _, f2 := p.branch()
		f2.trade("t1", "1", yesterday())
		f0.settleAll("1000")
		claw(f0, "cb1", "t1", "200")
		f2.trade("t2", "1", yesterday())
		s := f0.settlement()
		p.requireSettlement(s, "OPEN expected 800 carried 0 paid 0 outstanding 800")
		claw(f0, "cb2", "t2", "1000")
		p.requireSettlement(release(s.ID), "RELEASED expected -200 carried 0 paid 0 outstanding 0")
		p.requireHeldInvariant(f0.tenant)

		f2.trade("t3", "1", yesterday())
		s = f0.settlement()
		p.requireSettlement(s, "OPEN expected 1000 carried 200 paid 0 outstanding 800")
		f2.trade("t4", "1", yesterday())
		other := f0.settlement()
		p.requireSettlement(other, "OPEN expected 1000 carried 0 paid 0 outstanding 1000")

		// Deleting the settlement gives the credit back, for exactly one of the next ones.
		code, body := p.call(p.super, http.MethodDelete, "/settlements/"+s.ID, "")
		equal(t, http.StatusOK, code, body)
		codes := parallel(repeat(4, func() int { code, _ := f0.createSettlement(yesterday()); return code })...)
		equal(t, 1, tally(codes, http.StatusCreated), codes)
		equal(t, "200", p.text(`SELECT trim_scale(SUM(carried_usd))::text FROM broker_settlements WHERE tenant_id = $1`, f0.tenant))
		id := p.text(`SELECT id::text FROM broker_settlements WHERE tenant_id = $1 AND carried_usd > 0`, f0.tenant)
		code, body = p.pay(id, "800.01", "above")
		equal(t, "422 payment_above_outstanding", codeOf(t, code, body))
		p.requireSettlement(p.approve(id, "800", "x"), "RELEASED expected 1000 carried 200 paid 800 outstanding 0")
		f2.trade("t5", "1", yesterday())
		p.requireSettlement(f0.settlement(), "OPEN expected 1000 carried 0 paid 0 outstanding 1000")
		p.requireHeldInvariant(f0.tenant)
	})

	t.Run("paid before the recall", func(t *testing.T) {
		f0, f1, f2 := p.branch()
		f2.trade("t1", "1", yesterday())
		s := f0.settlement()
		pay(s.ID, "900", "a")
		claw(f0, "cb1", "t1", "990")
		p.requireSettlement(release(s.ID), "RELEASED expected 10 carried 0 paid 900 outstanding 0")

		// A credit larger than the next settlement pays it whole and the rest stays.
		code, body := f2.ingest("small", "400", "USD")
		equal(t, http.StatusOK, code, body)
		p.exec(`UPDATE transactions SET close_time = $2 WHERE tenant_id = $1`, f0.tenant, yesterday())
		s = f0.settlement()
		p.requireSettlement(s, "OPEN expected 400 carried 400 paid 0 outstanding 0")
		// The recall of a trade paid with credit returns credit too.
		claw(f0, "cb2", "small", "100")
		p.requireSettlement(release(s.ID), "RELEASED expected 300 carried 400 paid 0 outstanding 0")
		f0.requireMoney("paid with credit", []*pgMember{f0, f1, f2}, "94/0", "130.2/0", "86.8/0") // 30% / 42% / 28% of 310
		f2.trade("t2", "1", yesterday())
		p.requireSettlement(f0.settlement(), "OPEN expected 1000 carried 590 paid 0 outstanding 410") // 900 - 10 - 300
	})
}

func TestPG_MistypedPaymentIsVoided(t *testing.T) {
	p := newPgEnv(t)
	f0, f1, f2 := p.branch()
	f2.trade("t", "1", yesterday())
	s := f0.settlement()
	code, body := p.pay(s.ID, "1000", "ft 001")
	equal(t, http.StatusOK, code, body)
	payment := p.decodeSettlement(body).Payments[0]
	equal(t, "FT001", payment.Reference)
	void := func(settlement, payment string) string {
		code, body := p.call(p.super, http.MethodDelete, "/settlements/"+settlement+"/payments/"+payment, "")
		return codeOf(t, code, body)
	}
	equal(t, "404 settlement_payment_not_found", void(s.ID, uuid.NewString()))
	equal(t, "200 ", void(s.ID, payment.ID))
	equal(t, "404 settlement_payment_not_found", void(s.ID, payment.ID))
	code, body = p.release(s.ID)
	equal(t, "409 settlement_underpaid", codeOf(t, code, body))
	contains(t, p.text(`SELECT old_value::text FROM admin_audit_logs WHERE target_id = $1 AND action = 'settlement.payment_void'`, s.ID), "FT001")

	// The reference is free again, but not twice in another spelling.
	code, body = p.pay(s.ID, "100", "FT001")
	equal(t, http.StatusOK, code, body)
	code, body = p.pay(s.ID, "900", " ft0 01 ")
	equal(t, "409 duplicate_reference", codeOf(t, code, body))
	p.approve(s.ID, "900", "FT002")
	f0.requireMoney("released", []*pgMember{f0, f1, f2}, "301/0", "420/0", "280/0")
	equal(t, "409 settlement_not_open", void(s.ID, payment.ID))
}

func TestPG_ConfirmedOverpaymentBecomesCredit(t *testing.T) {
	p := newPgEnv(t)
	f0, f1, f2 := p.branch()
	f2.trade("t1", "1", yesterday())
	s := f0.settlement()
	code, body := f0.clawback("cb", "t1", "200", "USD") // the broker had already sent 1000
	equal(t, http.StatusOK, code, body)
	code, body = p.pay(s.ID, "1000", "wire")
	equal(t, "422 payment_above_outstanding", codeOf(t, code, body))
	code, body = p.call(p.super, http.MethodPost, "/settlements/"+s.ID+"/payments", fmt.Sprintf(
		`{"amount_usd":"1000","reference":"wire","paid_at":%q,"allow_overpaid":true}`, time.Now().UTC().Format(time.RFC3339)))
	equal(t, http.StatusOK, code, body)
	code, body = p.release(s.ID)
	equal(t, http.StatusOK, code, body)
	f0.requireMoney("only the owed amount is released", []*pgMember{f0, f1, f2}, "241/0", "336/0", "224/0")
	f2.trade("t2", "1", yesterday())
	p.requireSettlement(f0.settlement(), "OPEN expected 1000 carried 200 paid 0 outstanding 800")
	p.requireHeldInvariant(f0.tenant)
}

func TestPG_RecallMustNameTheTradesAccount(t *testing.T) {
	p := newPgEnv(t)
	f0 := p.member("1")
	account := p.account(f0.tenant, &f0.id)
	code, body := f0.ingestOn(account, "t")
	equal(t, http.StatusOK, code, body)
	w := p.tradeWorker()
	deliver := func(id, number string) {
		t.Helper()
		raw, err := json.Marshal(contracts.RebateEvent{SchemaVersion: contracts.CurrentSchemaVersion, TenantID: f0.tenant, Type: contracts.RebateEventClawback,
			Clawback: &contracts.RebateClawback{ClawbackID: id, OriginalTicket: "t", AccountNumber: number, Amount: decimal.NewFromInt(10), Currency: "USD", Reason: "OTHER"}})
		if err != nil {
			t.Fatal(err)
		}
		if err := w.Handle(context.Background(), "k", raw); err != nil {
			t.Fatal("the account's queue is blocked:", err)
		}
	}
	before := f0.held()
	deliver("wrong", "someone-else")
	equal(t, before, f0.held())
	equal(t, 1, p.count(`SELECT COUNT(*) FROM ingest_failures WHERE tenant_id = $1 AND ref = 'wrong' AND status = 'OPEN'`, f0.tenant))
	deliver("right", account.String()[:12])
	equal(t, 1, p.count(`SELECT COUNT(*) FROM transactions WHERE tenant_id = $1 AND external_transaction_id = 'right'`, f0.tenant))
	p.requireHeldInvariant(f0.tenant)
}

type overview struct {
	Metrics struct {
		ActualProfit          string
		AccumulatedCommission string `json:"accumulatedCommissionF0"`
	}
	Split struct {
		Total, SampleTicket, OwnAmount string
		You                            struct{ Amount string }
		Traders, F1, F2                *struct {
			Amount string
			Count  int
		}
	}
	TopAgents  []struct{ ID, Lots, KeepAmount string }
	TopTraders []struct{ ID, Lots, TraderAmount, KeepAmount string }
}

func (m *pgMember) overview() (o overview, raw string) {
	m.p.t.Helper()
	code, body := m.p.do(m.token(), http.MethodGet, "/analytics/overview", "")
	equal(m.p.t, http.StatusOK, code, body)
	var res struct{ Data overview }
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		m.p.t.Fatal(err, body)
	}
	return res.Data, body
}

func TestPG_NewF1SeesNothingOfTheOldBranch(t *testing.T) {
	p := newPgEnv(t)
	f0, a, f2 := p.branch() // 70 / 40
	linked := time.Now().UTC().Add(-48 * time.Hour)
	b := f0.child("F1", linked)
	p.agree(f0, b, "50", "10", linked)
	b.trade("b-own", "1", yesterday())
	f2.trade("old", "3", time.Now().Add(-time.Hour))
	code, body := f0.clawback("cb-old", "old", "100", "USD")
	equal(t, http.StatusOK, code, body)
	f2.becomes("F2", b, time.Now())

	o, raw := b.overview()
	equal(t, "you 0, traders 0 of 0, total 0, own 500", fmt.Sprintf("you %s, traders %s of %d, total %s, own %s", o.Split.You.Amount, o.Split.Traders.Amount, o.Split.Traders.Count, o.Split.Total, o.Split.OwnAmount))
	equal(t, "500 500", o.Metrics.AccumulatedCommission+" "+o.Metrics.ActualProfit)
	equal(t, "0 lots, trader 0, keep 0", fmt.Sprintf("%s lots, trader %s, keep %s", o.TopTraders[0].Lots, o.TopTraders[0].TraderAmount, o.TopTraders[0].KeepAmount))
	_, list := p.do(b.token(), http.MethodGet, "/trades", "")
	code, detail := p.do(b.token(), http.MethodGet, "/trades/old", "")
	equal(t, http.StatusForbidden, code, detail)
	// 420 and 378 are A's share before and after the recall, 280 and 252 the F2's.
	for name, body := range map[string]string{"overview": raw, "trades": list, "detail": detail} {
		for _, leak := range []string{`"old"`, "cb-old", a.id.String(), `"420"`, `"378"`, `"280"`, `"252"`, `"42"`, `"28"`} {
			if strings.Contains(body, leak) {
				t.Fatal(name, "shows", leak, "of the old branch:", body)
			}
		}
	}

	f2.trade("new", "2", time.Now().Add(3*time.Second))
	o, _ = b.overview()
	equal(t, "you 450, traders 50 of 1; 2 lots, trader 50, keep 450", fmt.Sprintf("you %s, traders %s of %d; %s lots, trader %s, keep %s",
		o.Split.You.Amount, o.Split.Traders.Amount, o.Split.Traders.Count, o.TopTraders[0].Lots, o.TopTraders[0].TraderAmount, o.TopTraders[0].KeepAmount))
	o, _ = a.overview()
	equal(t, "you 378, traders 252; 3 lots, trader 252, keep 378", fmt.Sprintf("you %s, traders %s; %s lots, trader %s, keep %s",
		o.Split.You.Amount, o.Split.Traders.Amount, o.TopTraders[0].Lots, o.TopTraders[0].TraderAmount, o.TopTraders[0].KeepAmount), "A keeps what he earned")
}

func TestPG_NewF0SplitLeavesOutTheOldF0(t *testing.T) {
	p := newPgEnv(t)
	old, f1, f2 := p.branch()
	p.exec(`UPDATE tenant_users SET tree_path = id::text WHERE id = $1`, old.id)
	next := old.outsider()
	f2.trade("before", "1", yesterday())
	next.becomes("F0", nil, time.Now())
	f1.becomes("F1", next, time.Now())
	p.deal(next, &f1.id, "70", time.Now())
	show := func() string {
		o, _ := next.overview()
		return fmt.Sprintf("you %s, F1 %s, F2 %s, accumulated %s", o.Split.You.Amount, o.Split.F1.Amount, o.Split.F2.Amount, o.Metrics.AccumulatedCommission)
	}
	equal(t, "you 0, F1 0, F2 0, accumulated 0", show())
	f2.trade("after", "1", time.Now().Add(3*time.Second))
	equal(t, "you 300, F1 420, F2 280, accumulated 300", show())
}

// The old F0 is an F2 now but still holds F0 slices: a release and a recall must take the same wallets in the same order.
func TestPG_ReleaseAndRecallAfterReplacingTheF0DoNotDeadlock(t *testing.T) {
	p := newPgEnv(t)
	for i := range 6 {
		old, f1, f2 := p.branch()
		p.exec(`UPDATE tenant_users SET tree_path = id::text WHERE id = $1`, old.id)
		next := old.outsider()
		f2.trade("paid", "1", yesterday())
		s := old.settlement()
		code, body := p.pay(s.ID, "1000", "all")
		equal(t, http.StatusOK, code, body)
		f2.trade("recalled", "1", yesterday())
		next.becomes("F0", nil, time.Now())

		// All three wait for their first wallet and then go for the next one together.
		tx, err := p.db.Begin(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(context.Background(), `SELECT 1 FROM wallet_accounts WHERE tenant_id = $1 FOR UPDATE`, old.tenant); err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(300*time.Millisecond, func() { _ = tx.Commit(context.Background()) })
		codes := parallel(
			func() int { code, _ := p.release(s.ID); return code },
			func() int { code, _ := old.clawback("cb", "recalled", "500", "USD"); return code },
			func() int {
				code, _ := p.call(p.super, http.MethodPost, "/trades/ingest", strings.Replace(ingestBody(f2.tenant, f2.id.String(), f2.id, "late"),
					time.Now().UTC().Format("2006-01-02"), yesterday().Format("2006-01-02"), 1))
				return code
			},
		)
		equal(t, 3, tally(codes, http.StatusOK), i, codes)
		old.requireMoney("settled", []*pgMember{old, f1, f2}, "301/450", "420/630", "280/420")
	}
}

func TestPG_MemberLedgerExplainsEveryRow(t *testing.T) {
	p := newPgEnv(t)
	f0, f1, f2 := p.branch()
	f2.trade("t", "1", yesterday())
	code, body := p.call(p.super, http.MethodPost, "/trades/clawback", fmt.Sprintf(
		`{"tenant_id":%q,"external_transaction_id":"cb","original_external_transaction_id":"t","recall_amount":"100","currency":"USD","reason":"FRAUD"}`, f0.tenant))
	equal(t, http.StatusOK, code, body)
	f0.settleAll("900")
	withdrawal := f0.mustWithdraw("50", "w", "PENDING")

	type row struct {
		Type, Amount, Ref, Reason string
		HeldBefore                string `json:"held_before"`
		HeldAfter                 string `json:"held_after"`
		AvailableAfter            string `json:"available_after"`
	}
	read := func(token, path string) (rows []row, raw string) {
		t.Helper()
		code, body := p.do(token, http.MethodGet, path, "")
		equal(t, http.StatusOK, code, body)
		var res struct{ Data []row }
		if err := json.Unmarshal([]byte(body), &res); err != nil {
			t.Fatal(err)
		}
		return res.Data, body
	}
	want := []row{
		{"WITHDRAW_HOLD", "50", withdrawal, "", "0", "0", "221"},
		{"COMMISSION_RELEASE", "270", "", "", "270", "0", "271"},
		{"CLAWBACK", "30", "t", "FRAUD", "300", "270", "1"},
		{"COMMISSION", "300", "t", "", "0", "300", "1"},
		{"ADJUSTMENT", "1", "", "test", "0", "0", "1"},
	}
	mine, raw := read(f0.token(), "/ledger")
	equal(t, fmt.Sprint(want), fmt.Sprint(mine))
	for _, hidden := range []string{"wallet_account_id", "reference_id", f1.id.String(), f2.id.String()} {
		if strings.Contains(raw, hidden) {
			t.Fatal("member ledger shows", hidden, raw)
		}
	}
	page, raw := read(f0.token(), "/ledger?page=2&page_size=2")
	equal(t, fmt.Sprint(want[2:4]), fmt.Sprint(page))
	contains(t, raw, `"total_items":5`)

	code, body = p.call(p.super, http.MethodGet, f0.account("ledger"), "")
	equal(t, http.StatusOK, code, body)
	contains(t, body, `"reason":"FRAUD"`)
	contains(t, body, `"held_after":"270"`)
	code, body = p.call(p.super, http.MethodGet, "/ledger", "")
	equal(t, http.StatusForbidden, code, body)
	_, body = p.do(f1.token(), http.MethodGet, "/balances/"+f1.path(), "")
	contains(t, body, `"held_balance":"0"`)
	_, body = p.do(f2.token(), http.MethodGet, "/trades/t", "")
	contains(t, body, `"reason":"FRAUD"`)
	equal(t, 1, p.partnerEvents(f0.tenant, "trade.created"))
}

// createNow settles until now: the request names no day.
func (m *pgMember) createNow() (int, string) {
	return m.p.call(m.p.super, http.MethodPost, "/settlements", fmt.Sprintf(`{"tenant_id":%q}`, m.tenant))
}

func TestPG_SettlesAtAnyTimeOfTheDay(t *testing.T) {
	p := newPgEnv(t)
	f0, f1, f2 := p.branch()
	members := []*pgMember{f0, f1, f2}

	// Two settlements within one day, each with only the trades closed since the one before
	for i := range 2 {
		f2.trade(fmt.Sprint("today", i), "1", time.Now())
		before := time.Now()
		code, body := f0.createNow()
		equal(t, http.StatusCreated, code, body)
		s := p.decodeSettlement(body)
		equal(t, "1000 1", fmt.Sprint(s.ExpectedUsd, " ", s.TradeCount))
		equal(t, 1, p.count(`SELECT COUNT(*) FROM broker_settlements WHERE id = $1 AND cutoff BETWEEN $2 AND $3`, s.ID, before.Add(-time.Millisecond), time.Now()))
		equal(t, "RELEASED", p.approve(s.ID, "1000", fmt.Sprint("ref", i)).Status)
		p.requireHeldInvariant(f0.tenant)
	}
	f0.requireMoney("both are released", members, "601/0", "840/0", "560/0")
	equal(t, 2, p.count(`SELECT COUNT(*) FROM broker_settlements WHERE tenant_id = $1`, f0.tenant), "the history keeps both")

	code, body := f0.createNow()
	equal(t, "422 nothing_to_settle", codeOf(t, code, body))
	f2.trade("ahead", "1", time.Now().Add(time.Hour))
	code, body = f0.createNow()
	equal(t, "422 nothing_to_settle", codeOf(t, code, body), "a trade that closes later waits")
}

func TestPG_ParallelSettlementsTakeATradeOnce(t *testing.T) {
	p := newPgEnv(t)
	f0, _, f2 := p.branch()
	f2.trade("t1", "1", time.Now())
	create := func() int { code, _ := f0.createNow(); return code }
	codes := parallel(create, create, create, create)
	equal(t, 1, tally(codes, http.StatusCreated), codes)
	equal(t, 1, p.count(`SELECT COUNT(*) FROM broker_settlements WHERE tenant_id = $1`, f0.tenant))
}
