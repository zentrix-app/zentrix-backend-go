//go:build pgintegration

package module

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
)

// feeSince seeds a rate that is in force from a moment in the past, which the API cannot do.
func (p *pgEnv) feeSince(tenant uuid.UUID, symbol, usdPerLot string, from time.Time) {
	p.t.Helper()
	p.exec(`INSERT INTO platform_fee_rates (tenant_id, symbol, usd_per_lot, effective_from, created_by) VALUES ($1, $2, $3::text::numeric, $4, $5)`, tenant, symbol, usdPerLot, from, p.super)
}

func (p *pgEnv) setFee(tenant uuid.UUID, symbol, usdPerLot string) (int, string) {
	return p.call(p.super, http.MethodPut, "/platform-fees/"+tenant.String(), fmt.Sprintf(`{"symbol":%q,"usd_per_lot":%q}`, symbol, usdPerLot))
}

func (p *pgEnv) endFee(tenant uuid.UUID, symbol string) (int, string) {
	return p.call(p.super, http.MethodDelete, "/platform-fees/"+tenant.String()+"?symbol="+url.QueryEscape(symbol), "")
}

// sold ingests a trade of m with every figure that decides the fee.
func (m *pgMember) sold(ticket, symbol, lots, rebate, currency string, closed time.Time) string {
	m.p.t.Helper()
	code, body := m.p.call(m.p.super, http.MethodPost, "/trades/ingest", fmt.Sprintf(
		`{"tenant_id":%q,"tenant_user_id":%q,"trading_account_id":%q,"external_transaction_id":%q,"symbol":%q,"lots":%q,"close_time":%q,"rebate_amount":%q,"rebate_currency":%q}`,
		m.tenant, m.id, m.id, ticket, symbol, lots, closed.Format(time.RFC3339Nano), rebate, currency))
	equal(m.p.t, http.StatusOK, code, body)
	return body
}

func (m *pgMember) recalled(id, ticket, amount string) {
	m.p.t.Helper()
	code, body := m.clawback(id, ticket, amount, "USD")
	equal(m.p.t, http.StatusOK, code, body)
}

// feeOf is "fee per-lot held" of a trade or recall, "-" when no rate applied.
func (p *pgEnv) feeOf(tenant uuid.UUID, ticket string) string {
	p.t.Helper()
	return p.text(`SELECT concat_ws(' ', trim_scale(platform_fee_usd), COALESCE(trim_scale(platform_fee_per_lot)::text, '-'), platform_fee_held::text)
		FROM transactions WHERE tenant_id = $1 AND external_transaction_id = $2`, tenant, ticket)
}

// earned is what the broker's trades brought into the platform wallet, held what still waits for a release.
func (p *pgEnv) platform(tenant uuid.UUID) string {
	p.t.Helper()
	return p.text(`SELECT trim_scale((SELECT COALESCE(SUM(amount_usd), 0) FROM platform_ledgers WHERE tenant_id = $1))::text || '/' ||
		trim_scale((SELECT COALESCE(SUM(platform_fee_usd), 0) FROM transactions WHERE tenant_id = $1 AND platform_fee_held))::text`, tenant)
}

func (p *pgEnv) platformRows(tenant uuid.UUID) string {
	p.t.Helper()
	return p.text(`SELECT COALESCE(string_agg(type || ' ' || trim_scale(amount_usd), ', ' ORDER BY seq), '') FROM platform_ledgers WHERE tenant_id = $1`, tenant)
}

func (p *pgEnv) platformBalance() decimal.Decimal {
	p.t.Helper()
	return decimal.RequireFromString(p.text(`SELECT balance_usd::text FROM platform_wallet`))
}

// requireBooks is every money rule of the platform fee for one broker, and those of the wallet all brokers share.
func (p *pgEnv) requireBooks(tenant uuid.UUID) {
	p.t.Helper()
	p.requireHeldInvariant(tenant)
	for rule, sql := range map[string]string{
		"rebate is the fee and the shares": `SELECT COUNT(*) FROM transactions t WHERE t.tenant_id = $1 AND t.status = 'PROCESSED' AND t.rebate_usd <>
			t.platform_fee_usd + (SELECT COALESCE(SUM(commission_amount), 0) FROM commission_transactions WHERE transaction_id = t.id)`,
		"base amount is the net rebate": `SELECT COUNT(*) FROM transactions t JOIN commission_transactions c ON c.transaction_id = t.id
			WHERE t.tenant_id = $1 AND c.base_amount <> t.rebate_usd - t.platform_fee_usd`,
		"a waiting trade has no fee": `SELECT COUNT(*) FROM transactions WHERE tenant_id = $1 AND status = 'PENDING' AND (platform_fee_usd <> 0 OR platform_fee_held OR platform_fee_per_lot IS NOT NULL)`,
		"only a fee is held":         `SELECT COUNT(*) FROM transactions WHERE tenant_id = $1 AND platform_fee_held AND platform_fee_usd = 0`,
		"fee and shares are held together": `SELECT COUNT(*) FROM transactions t JOIN commission_transactions c ON c.transaction_id = t.id
			WHERE t.tenant_id = $1 AND t.platform_fee_usd <> 0 AND c.held <> t.platform_fee_held`,
		"no share of zero": `SELECT COUNT(*) FROM commission_transactions WHERE tenant_id = $1 AND commission_amount = 0`,
		"nothing held after the release": `SELECT COUNT(*) FROM transactions t JOIN broker_settlements s ON s.id = t.settlement_id
			WHERE t.tenant_id = $1 AND s.status = 'RELEASED' AND t.platform_fee_held`,
		"no trade gives back more than it was charged": `SELECT COUNT(*) FROM transactions o WHERE o.tenant_id = $1 AND o.type = 'TRADE' AND o.platform_fee_usd +
			(SELECT COALESCE(SUM(platform_fee_usd), 0) FROM transactions WHERE original_transaction_id = o.id) NOT BETWEEN 0 AND o.platform_fee_usd`,
		"no member gives back more than he got": `SELECT COUNT(*) FROM commission_transactions o WHERE o.tenant_id = $1 AND o.reversal_of_id IS NULL AND o.commission_amount +
			(SELECT COALESCE(SUM(commission_amount), 0) FROM commission_transactions WHERE reversal_of_id = o.id) NOT BETWEEN 0 AND o.commission_amount`,
		"a fully recalled trade leaves nothing": `SELECT COUNT(*) FROM transactions o JOIN LATERAL (SELECT SUM(rebate_usd) AS rebate, SUM(platform_fee_usd) AS fee
			FROM transactions WHERE original_transaction_id = o.id) c ON TRUE WHERE o.tenant_id = $1 AND c.rebate = -o.rebate_usd AND c.fee <> -o.platform_fee_usd`,
		"the wallet got what is no longer held": `SELECT COUNT(*) FROM (SELECT (SELECT COALESCE(SUM(amount_usd), 0) FROM platform_ledgers WHERE tenant_id = $1) AS booked,
			(SELECT COALESCE(SUM(platform_fee_usd), 0) FROM transactions WHERE tenant_id = $1 AND NOT platform_fee_held) AS due) x WHERE booked <> due`,
	} {
		equal(p.t, 0, p.count(sql, tenant), rule)
	}
	for rule, sql := range map[string]string{
		"balance is the sum of the ledger": `SELECT COUNT(*) FROM platform_wallet WHERE balance_usd <> (SELECT COALESCE(SUM(amount_usd), 0) FROM platform_ledgers)`,
		"running balance":                  `SELECT COUNT(*) FROM (SELECT balance_after, SUM(amount_usd) OVER (ORDER BY seq) AS running FROM platform_ledgers) x WHERE balance_after <> running`,
		"transfers": `SELECT COUNT(*) FROM platform_transfers t WHERE (SELECT COALESCE(SUM(amount_usd), 0) FROM platform_ledgers WHERE transfer_id = t.id) <>
			CASE WHEN t.voided_at IS NULL THEN -t.amount_usd ELSE 0 END`,
	} {
		equal(p.t, 0, p.count(sql), rule)
	}
}

// The example of user-spec 4.7.
func TestPG_PlatformFeeOfTheSpec(t *testing.T) {
	p := newPgEnv(t)
	f0, f1, f2 := p.branch()
	all := []*pgMember{f0, f1, f2}
	p.feeSince(f0.tenant, "XAUUSD", "1", hoursAgo(40))
	start := p.platformBalance()

	bodies := []string{f2.sold("t", "XAUUSD", "125", "1000", "USD", yesterday())}
	equal(t, "125 1 true", p.feeOf(f0.tenant, "t"))
	f0.requireMoney("split", all, "1/262.5", "0/367.5", "0/245")
	bodies = append(bodies, f2.sold("t", "XAUUSD", "125", "1000", "USD", yesterday())) // delivered again
	code, body := f0.clawback("cb", "t", "200", "USD")
	equal(t, http.StatusOK, code, body)
	bodies = append(bodies, body)
	f0.recalled("cb", "t", "200")
	equal(t, "-25 1 true", p.feeOf(f0.tenant, "cb"))
	f0.requireMoney("recalled", all, "1/210", "0/294", "0/196")
	equal(t, "0/100", p.platform(f0.tenant))
	p.requireBooks(f0.tenant)

	// The broker owes the gross amount.
	s := f0.settlement()
	equal(t, "800", s.ExpectedUsd)
	code, body = p.pay(s.ID, "800", "all")
	equal(t, http.StatusOK, code, body)
	equal(t, "0/100", p.platform(f0.tenant), "a payment alone brings nothing")
	release := func() int {
		code, body := p.release(s.ID)
		if code == http.StatusOK {
			bodies = append(bodies, body)
		}
		return code
	}
	codes := parallel(release, release, release)
	equal(t, 1, tally(codes, http.StatusOK), codes)
	f0.requireMoney("released", all, "211/0", "294/0", "196/0")
	equal(t, "FEE 100", p.platformRows(f0.tenant))
	equal(t, "100", p.platformBalance().Sub(start).String())
	p.requireBooks(f0.tenant)

	// Released money: the fee goes back at once, and the settlement that nets the recall does not take it again.
	f0.recalled("cb2", "t", "400")
	equal(t, "-50 1 false", p.feeOf(f0.tenant, "cb2"))
	f0.requireMoney("recalled after the release", all, "106/0", "147/0", "98/0")
	equal(t, "FEE 100, CLAWBACK -50", p.platformRows(f0.tenant))
	f2.sold("t2", "XAUUSD", "10", "1000", "USD", yesterday())
	next := f0.settlement()
	equal(t, "600", next.ExpectedUsd)
	p.approve(next.ID, "600", "rest")
	equal(t, "FEE 100, CLAWBACK -50, FEE 10", p.platformRows(f0.tenant))
	p.requireBooks(f0.tenant)

	// Nobody but a super admin may learn of the fee.
	for _, body := range bodies {
		if strings.Contains(strings.ToLower(body), "platform") {
			t.Fatal("the fee is in a response:", body)
		}
	}
	equal(t, 0, p.count(`SELECT COUNT(*) FROM outbox_messages WHERE service LIKE 'wallet-svc%' AND convert_from(payload, 'UTF8') LIKE '%' || $1 || '%'
		AND (convert_from(payload, 'UTF8') ILIKE '%platform%' OR convert_from(payload, 'UTF8') ILIKE '%phí%')`, f0.tenant.String()))
	equal(t, 1, p.notificationRows("partner-events", `e->>'tenant_id' = $1::text AND e->>'type' = 'commission.settled' AND (e->'data'->>'amount_usd')::numeric = 800`, f0.tenant.String()), "gross")
	equal(t, 0, p.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE tenant_id = $1 AND (old_value::text ILIKE '%platform%' OR new_value::text ILIKE '%platform%')`, f0.tenant), "operators read these")
	equal(t, "100", p.text(`SELECT new_value->>'platform_fee_usd' FROM admin_audit_logs WHERE target_id = $1 AND action = 'platform_fee.release' AND tenant_id IS NULL`, s.ID))
}

func TestPG_PlatformFeeRateOfASymbol(t *testing.T) {
	p := newPgEnv(t)
	f0, _, f2 := p.branch()
	p.feeSince(f0.tenant, "*", "2", hoursAgo(40))
	p.feeSince(f0.tenant, "XAUUSD", "5.5", hoursAgo(40))
	p.feeSince(f0.tenant, "FREE", "0", hoursAgo(40))
	for i, tc := range []struct{ symbol, lots, rebate, currency, want string }{
		{"XAUUSD", "3", "1000", "USD", "16.5 5.5 true"},
		{" xauusd ", "3", "1000", "USD", "16.5 5.5 true"},
		{"XAUUSDm", "3", "1000", "USD", "6 2 true"},
		{"", "3", "1000", "USD", "6 2 true"},
		{"free", "3", "1000", "USD", "0 0 false"},
		{"XAUUSD", "0", "1000", "USD", "0 5.5 false"},
		{"XAUUSD", "3", "0", "USD", "0 5.5 false"},
		{"XAUUSD", "0.01", "1000", "USD", "0.055 5.5 true"},
		{"XAUUSD", "300", "1000", "USC", "10 5.5 true"}, // 3 lots would be 16.5: capped at the 10 USD the broker pays
		{"EURUSD", "125", "1000", "USC", "2.5 2 true"},
	} {
		ticket := fmt.Sprint("t", i)
		f2.sold(ticket, tc.symbol, tc.lots, tc.rebate, tc.currency, yesterday())
		equal(t, tc.want, p.feeOf(f0.tenant, ticket), fmt.Sprintf("%+v", tc))
	}
	p.requireBooks(f0.tenant)

	other0, other1, other2 := p.branch()
	other2.sold("t", "XAUUSD", "3", "1000", "USD", yesterday())
	equal(t, "0 - false", p.feeOf(other0.tenant, "t"), "another broker's rate")
	other0.requireMoney("no fee", []*pgMember{other0, other1, other2}, "1/300", "0/420", "0/280")
	other0.recalled("cb", "t", "200")
	equal(t, "0 - false", p.feeOf(other0.tenant, "cb"))
	other0.requireMoney("no fee", []*pgMember{other0, other1, other2}, "1/240", "0/336", "0/224")
	other0.settleAll("800")
	other0.recalled("cb2", "t", "800")
	equal(t, "", p.platformRows(other0.tenant))
	p.requireBooks(other0.tenant)
}

func TestPG_PlatformFeeFollowsTheCloseTime(t *testing.T) {
	p := newPgEnv(t)
	f0, _, f2 := p.branch()
	set := func(symbol, rate string) (id string) {
		t.Helper()
		code, body := p.setFee(f0.tenant, symbol, rate)
		equal(t, http.StatusOK, code, body)
		var res struct {
			Data struct {
				ID, Symbol string
				TenantID   string `json:"tenant_id"`
				UsdPerLot  string `json:"usd_per_lot"`
				Effective  string `json:"effective_from"`
			}
		}
		if err := json.Unmarshal([]byte(body), &res); err != nil {
			t.Fatal(err)
		}
		equal(t, strings.ToUpper(strings.TrimSpace(symbol))+" "+rate+" "+f0.tenant.String(), res.Data.Symbol+" "+res.Data.UsdPerLot+" "+res.Data.TenantID)
		return res.Data.ID
	}
	moments := []time.Time{time.Now()}
	// The marks are well apart, so the clocks of the test and the database need not agree to the microsecond.
	mark := func() {
		time.Sleep(60 * time.Millisecond)
		moments = append(moments, time.Now())
		time.Sleep(60 * time.Millisecond)
	}
	time.Sleep(60 * time.Millisecond)
	first := set("*", "1")
	equal(t, first, set("*", "1"), "the same rate changes nothing")
	mark()
	set(" xauusd", "2")
	mark()
	set("XAUUSD", "3")
	mark()
	code, body := p.endFee(f0.tenant, "xauusd")
	equal(t, http.StatusOK, code, body)
	mark()
	code, body = p.endFee(f0.tenant, "*")
	equal(t, http.StatusOK, code, body)
	mark()
	code, body = p.endFee(f0.tenant, "*")
	equal(t, "404 platform_fee_rate_not_found", codeOf(t, code, body))

	// Every trade arrives after all the changes, newest first.
	for i := len(moments) - 1; i >= 0; i-- {
		f2.sold(fmt.Sprint("t", i), "XAUUSD", "10", "1000", "USD", moments[i])
		equal(t, []string{"0 - false", "10 1 true", "20 2 true", "30 3 true", "10 1 true", "0 - false"}[i], p.feeOf(f0.tenant, fmt.Sprint("t", i)), i)
	}
	p.requireBooks(f0.tenant)
	equal(t, 5, p.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE target_id = $1 AND action LIKE 'platform_fee.%' AND category = 'SETTLEMENT' AND admin_id = $2 AND tenant_id IS NULL`,
		f0.tenant.String(), p.super))

	// Parallel changes leave one unbroken history.
	var fns []func() int
	for i := range 12 {
		fns = append(fns, func() int { code, _ := p.setFee(f0.tenant, "EURUSD", fmt.Sprint(i+1)); return code })
	}
	codes := parallel(fns...)
	equal(t, 12, tally(codes, http.StatusOK), codes)
	equal(t, "12 1", p.text(`SELECT COUNT(*) || ' ' || COUNT(*) FILTER (WHERE effective_to IS NULL) FROM platform_fee_rates WHERE tenant_id = $1 AND symbol = 'EURUSD'`, f0.tenant))
	equal(t, 0, p.count(`SELECT COUNT(*) FROM (SELECT effective_to, LEAD(effective_from) OVER (ORDER BY effective_from) AS next FROM platform_fee_rates
		WHERE tenant_id = $1 AND symbol = 'EURUSD') x WHERE effective_to IS DISTINCT FROM next`, f0.tenant))
}

func TestPG_WaitingTradeIsChargedWhenItIsSplit(t *testing.T) {
	p := newPgEnv(t)
	f0, a, _ := p.branch()
	p.feeSince(f0.tenant, "XAUUSD", "1", hoursAgo(10))
	x := f0.outsider()
	x.sold("w", "XAUUSD", "125", "1000", "USD", hoursAgo(3))
	p.requireWaiting(f0.tenant, "w")
	equal(t, "0 - false", p.feeOf(f0.tenant, "w"))
	p.requireBooks(f0.tenant)

	// The rate of the close, not of the split.
	code, body := p.setFee(f0.tenant, "XAUUSD", "7")
	equal(t, http.StatusOK, code, body)
	x.becomes("F2", a, hoursAgo(1))
	codes := parallel(func() int { p.splitWaiting(); return 0 }, func() int { p.splitWaiting(); return 0 })
	equal(t, 2, tally(codes, 0))
	equal(t, "125 1 true", p.feeOf(f0.tenant, "w"))
	p.requireShares(f0.tenant, "w", map[*pgMember]string{f0: "262.5", a: "367.5", x: "245"})
	p.requireBooks(f0.tenant)
}

func TestPG_FeeThatTakesTheWholeRebate(t *testing.T) {
	p := newPgEnv(t)
	f0, f1, f2 := p.branch()
	all := []*pgMember{f0, f1, f2}
	p.feeSince(f0.tenant, "*", "10", hoursAgo(40))
	for _, ticket := range []string{"before", "after"} {
		f2.sold(ticket, "XAUUSD", "125", "1000", "USD", yesterday())
		equal(t, "1000 10 true", p.feeOf(f0.tenant, ticket))
	}
	equal(t, 0, p.count(`SELECT COUNT(*) FROM commission_transactions WHERE tenant_id = $1`, f0.tenant))
	f0.recalled("b1", "before", "300")
	f0.recalled("b2", "before", "700")
	equal(t, "-700 10 true", p.feeOf(f0.tenant, "b2"))
	code, body := f0.clawback("b3", "before", "0.000001", "USD")
	equal(t, http.StatusBadRequest, code, body)
	equal(t, "0/1000", p.platform(f0.tenant))
	f0.settleAll("1000")
	equal(t, "1000/0", p.platform(f0.tenant))
	f0.recalled("a1", "after", "999.999999")
	f0.recalled("a2", "after", "0.000001")
	equal(t, "FEE 1000, CLAWBACK -999.999999, CLAWBACK -0.000001", p.platformRows(f0.tenant))
	f0.requireMoney("nobody got anything", all, "1/0", "0/0", "0/0")
	equal(t, 0, f2.noticeCount(contracts.NoticeClawback)+f2.noticeCount(contracts.NoticeCommissionReleased))
	p.requireBooks(f0.tenant)
}

func TestPG_PartialRecallsGiveTheWholeFeeBack(t *testing.T) {
	p := newPgEnv(t)
	parts := []string{"0.000001", "33.333333", "0.1", "266.566666", "699.999999", "0.000001"}
	for name, releaseAfter := range map[string]int{"before the release": len(parts), "after the release": 0, "across the release": 3} {
		f0, f1, f2 := p.branch()
		p.feeSince(f0.tenant, "*", "0.333333", hoursAgo(40))
		f2.sold("keep", "XAUUSD", "3", "100", "USD", yesterday()) // so that there is something to settle
		f2.sold("t", "XAUUSD", "7.77", "1000", "USD", yesterday())
		equal(t, "2.589997 0.333333 true", p.feeOf(f0.tenant, "t"))
		for i, part := range parts {
			if i == releaseAfter {
				f0.release()
			}
			f0.recalled(fmt.Sprint("cb", i), "t", part)
			p.requireBooks(f0.tenant)
		}
		if releaseAfter == len(parts) {
			f0.release()
		}
		equal(t, "0", p.text(`SELECT trim_scale(SUM(platform_fee_usd))::text FROM transactions WHERE tenant_id = $1 AND external_transaction_id <> 'keep'`, f0.tenant), name)
		equal(t, "0.999999/0", p.platform(f0.tenant), name)
		// What is left is the other trade alone.
		f0.requireMoney(name, []*pgMember{f0, f1, f2}, "30.700001/0", "41.58/0", "27.72/0")
	}
}

// release settles and releases all there is, paying what the broker owes to the cent.
func (m *pgMember) release() {
	m.p.t.Helper()
	s := m.settlement()
	m.p.approve(s.ID, s.OutstandingUsd, "ref-"+s.ID)
}

func TestPG_RealtimeReleaseChargesOnce(t *testing.T) {
	p := newPgEnv(t)
	for i := range 3 {
		all, wallet := p.broker("REALTIME")
		f0, f2 := all[0], all[2]
		p.feeSince(f0.tenant, "*", "1", hoursAgo(40))
		for n := range 3 {
			f2.sold(fmt.Sprint("t", n), "XAUUSD", "125", "1000", "USD", hoursAgo(float64(3-n)))
		}
		p.chain.send(wallet, "2500")
		codes := parallel(repeat(4, func() int { p.settle(); return 0 })...)
		equal(t, 4, tally(codes, 0), i)
		equal(t, "REALTIME RELEASED 2000 2000 0", f0.books(), "the money covers the gross rebate of two trades")
		equal(t, "FEE 250", p.platformRows(f0.tenant))
		equal(t, "250/125", p.platform(f0.tenant))
		f0.requireMoney("two released", all, "526/262.5", "735/367.5", "490/245")
		p.requireBooks(f0.tenant)
	}
}

func TestPG_ReleaseRacingRecallsKeepsTheFee(t *testing.T) {
	p := newPgEnv(t)
	type broker struct {
		f0 *pgMember
		id string
	}
	for i := range 6 {
		// Several brokers at once: they all meet on the one platform wallet.
		var brokers []broker
		var fns []func() int
		for range 3 {
			f0, _, f2 := p.branch()
			p.feeSince(f0.tenant, "*", "1.7", hoursAgo(40))
			for n := range 3 {
				f2.sold(fmt.Sprint("t", n), "XAUUSD", "125", "1000", "USD", yesterday())
			}
			s := f0.settlement()
			code, body := p.pay(s.ID, "3000", "all")
			equal(t, http.StatusOK, code, body)
			brokers = append(brokers, broker{f0, s.ID})
			fns = append(fns, func() int { code, _ := p.release(s.ID); return code })
			for n := range 3 {
				fns = append(fns, func() int {
					code, _ := f0.clawback(fmt.Sprint("cb", n), fmt.Sprint("t", n), []string{"1000", "333.333333", "0.01"}[n], "USD")
					return code
				})
			}
		}
		codes := parallel(fns...)
		equal(t, len(fns), tally(codes, http.StatusOK), i, codes)
		for _, b := range brokers {
			p.requireBooks(b.f0.tenant)
			// 637.5 less 212.5, 70.833333 (rounded down) and 0.002125, whichever side of the release each recall landed on.
			equal(t, "354.164542/0", p.platform(b.f0.tenant), i, p.platformRows(b.f0.tenant))
		}
	}
}

func transferBody(amount, hash string) string {
	return fmt.Sprintf(`{"amount":%q,"to_address":"0x52908400098527886E0F7030069857D2E4169EE7","tx_hash":%q,"transferred_at":%q,"note":" fees "}`,
		amount, hash, time.Now().UTC().Format(time.RFC3339))
}

// drained empties the shared platform wallet, or fills it up to zero, so a test knows its balance.
func (p *pgEnv) drained() {
	p.t.Helper()
	balance := p.platformBalance()
	if balance.IsNegative() {
		f0, _, f2 := p.branch()
		p.feeSince(f0.tenant, "*", "1000", hoursAgo(40))
		f2.sold("fill", "XAUUSD", "1000000", balance.Neg().String(), "USD", yesterday())
		f0.release()
	} else if balance.IsPositive() {
		p.ok(http.MethodPost, "/platform-transfers", transferBody(balance.String(), hexID(64)))
	}
	equal(p.t, "0", p.platformBalance().String())
}

func TestPG_PlatformTransfers(t *testing.T) {
	p := newPgEnv(t)
	p.drained()
	f0, _, f2 := p.branch()
	p.feeSince(f0.tenant, "*", "1", hoursAgo(40))
	f2.sold("t", "XAUUSD", "100", "1000", "USD", yesterday())
	hash := func() string { return hexID(64) }
	record := func(amount, hash string) (int, string) {
		return p.call(p.super, http.MethodPost, "/platform-transfers", transferBody(amount, hash))
	}
	code, body := record("1", hash())
	equal(t, "409 platform_balance_too_low", codeOf(t, code, body), "a held fee cannot be moved")
	equal(t, 0, p.count(`SELECT COUNT(*) FROM platform_transfers WHERE amount_usd = 1 AND created_at > NOW() - INTERVAL '1 second' AND voided_at IS NULL
		AND id NOT IN (SELECT transfer_id FROM platform_ledgers WHERE transfer_id IS NOT NULL)`), "nothing stays of a refused transfer")
	f0.settleAll("1000")
	equal(t, "100", p.platformBalance().String())

	// 100 covers three transfers of 30, however many arrive together.
	codes := parallel(repeat(8, func() int { code, _ := record("30", hash()); return code })...)
	equal(t, 3, tally(codes, http.StatusCreated), codes)
	equal(t, 5, tally(codes, http.StatusConflict), codes)
	equal(t, "10", p.platformBalance().String())
	p.requireBooks(f0.tenant)

	// One transaction is recorded once, however it is typed.
	same := hash()
	codes = parallel(func() int { code, _ := record("2", same); return code }, func() int { code, _ := record("2", "0x"+strings.ToUpper(same[2:])); return code },
		func() int { code, _ := record("2", same); return code })
	equal(t, 1, tally(codes, http.StatusCreated), codes)
	equal(t, 2, tally(codes, http.StatusConflict), codes)
	code, body = record("500", same)
	equal(t, "409 duplicate_tx_hash", codeOf(t, code, body))
	equal(t, "8", p.platformBalance().String())

	var id string
	p.scan(&id, `SELECT id::text FROM platform_transfers WHERE tx_hash = $1`, same)
	void := func(reason string) (int, string) {
		return p.call(p.super, http.MethodPost, "/platform-transfers/"+id+"/void", fmt.Sprintf(`{"reason":%q}`, reason))
	}
	code, body = void(" ")
	equal(t, "400 invalid_reason", codeOf(t, code, body))
	codes = parallel(repeat(4, func() int { code, _ := void("typo"); return code })...)
	equal(t, 1, tally(codes, http.StatusOK), codes)
	code, body = void("typo")
	equal(t, "409 platform_transfer_voided", codeOf(t, code, body))
	equal(t, "10", p.platformBalance().String())
	code, body = record("9.999999", same)
	equal(t, http.StatusCreated, code, body, "a voided hash can be recorded again")
	contains(t, body, `"amount_usd":"9.999999"`)
	contains(t, body, `"to_address":"0x52908400098527886e0f7030069857d2e4169ee7"`)
	contains(t, body, `"note":"fees"`)
	contains(t, body, `"voided_at":null`)
	code, body = p.call(p.super, http.MethodPost, "/platform-transfers/"+uuid.NewString()+"/void", `{"reason":"x"}`)
	equal(t, "404 platform_transfer_not_found", codeOf(t, code, body))
	equal(t, 2, p.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE target_id = $1 AND category = 'SETTLEMENT' AND admin_id = $2`, id, p.super))

	// A recall after the money left makes the balance negative, and nothing can be moved then.
	f0.recalled("cb", "t", "500")
	equal(t, "-49.999999", p.platformBalance().String())
	code, body = record("0.000001", hash())
	equal(t, "409 platform_balance_too_low", codeOf(t, code, body))
	p.requireBooks(f0.tenant)
	p.drained()
}

func TestPG_PlatformRoutesRefuseBadInputAndStrangers(t *testing.T) {
	p := newPgEnv(t)
	f0, _, _ := p.branch()
	for _, tc := range []struct{ symbol, rate, want string }{
		{"XAUUSD", "-1", "400 invalid_platform_fee_rate"}, {"XAUUSD", "1000.000001", "400 invalid_platform_fee_rate"},
		{"XAUUSD", "1.0000001", "400 invalid_platform_fee_rate"}, {"XAUUSD", "1e999999999", "400 invalid_platform_fee_rate"},
		{"XAUUSD", "1e-999999999", "400 invalid_platform_fee_rate"}, {" ", "1", "400 invalid_platform_fee_rate"},
		{strings.Repeat("X", 21), "1", "400 invalid_platform_fee_rate"},
		{strings.Repeat("X", 20), "1000", "200 "}, {"*", "0", "200 "},
	} {
		code, body := p.setFee(f0.tenant, tc.symbol, tc.rate)
		equal(t, tc.want, codeOf(t, code, body), tc.symbol, tc.rate)
	}
	code, _ := p.setFee(f0.tenant, "X", "abc")
	equal(t, http.StatusBadRequest, code)
	code, body := p.call(p.super, http.MethodPut, "/platform-fees/"+f0.tenant.String(), `{"symbol":"A\u0000B","usd_per_lot":"1"}`)
	equal(t, "400 invalid_platform_fee_rate", codeOf(t, code, body))
	code, body = p.setFee(uuid.New(), "X", "1")
	equal(t, "404 tenant_not_found", codeOf(t, code, body))
	code, body = p.endFee(f0.tenant, "")
	equal(t, "400 invalid_platform_fee_rate", codeOf(t, code, body))

	good := "0x" + strings.Repeat("a", 64)
	for name, b := range map[string]string{
		"zero": transferBody("0", good), "negative": transferBody("-1", good), "seven decimals": transferBody("0.0000001", good), "huge": transferBody("1e15", good),
		"endless": transferBody("1e999999999", good), "short hash": transferBody("1", "0xabc"),
		"address":   strings.Replace(transferBody("1", good), "0x5290", "0xzz90", 1),
		"tomorrow":  fmt.Sprintf(`{"amount":"1","to_address":"0x52908400098527886E0F7030069857D2E4169EE7","tx_hash":%q,"transferred_at":%q}`, good, time.Now().Add(24*time.Hour).Format(time.RFC3339)),
		"year zero": fmt.Sprintf(`{"amount":"1","to_address":"0x52908400098527886E0F7030069857D2E4169EE7","tx_hash":%q,"transferred_at":"0001-01-01T00:00:00Z"}`, good),
	} {
		code, body := p.call(p.super, http.MethodPost, "/platform-transfers", b)
		equal(t, "400 invalid_platform_transfer", codeOf(t, code, body), name)
	}

	before := p.count(`SELECT COUNT(*) FROM platform_fee_rates WHERE tenant_id = $1`, f0.tenant)
	operator, err := p.keys.Signer.GenerateAdminAccessToken(p.admin("OPERATOR", f0.tenant).String(), "OPERATOR")
	if err != nil {
		t.Fatal(err)
	}
	broker, err := p.keys.Signer.GenerateAdminAccessToken(p.admin("TENANT", f0.tenant).String(), "TENANT")
	if err != nil {
		t.Fatal(err)
	}
	for who, token := range map[string]string{"operator": operator, "broker": broker, "member": f0.token()} {
		for _, r := range [][3]string{
			{http.MethodPut, "/platform-fees/" + f0.tenant.String(), `{"symbol":"*","usd_per_lot":"9"}`}, {http.MethodDelete, "/platform-fees/" + f0.tenant.String() + "?symbol=*", ""},
			{http.MethodPost, "/platform-transfers", transferBody("1", good)}, {http.MethodPost, "/platform-transfers/" + uuid.NewString() + "/void", `{"reason":"x"}`},
		} {
			code, body := p.do(token, r[0], r[1], r[2])
			equal(t, http.StatusForbidden, code, who, r[1], body)
		}
	}
	equal(t, before, p.count(`SELECT COUNT(*) FROM platform_fee_rates WHERE tenant_id = $1`, f0.tenant))
}

// Random trades, recalls, settlements, rate changes and transfers, several at a time, never break a money rule.
func TestPG_PlatformBooksAfterRandomWork(t *testing.T) {
	p := newPgEnv(t)
	seed := uint64(time.Now().UnixNano())
	t.Log("seed", seed)
	rnd := rand.New(rand.NewPCG(seed, 1))
	f0, f1, f2 := p.branch()
	other := f0.outsider()
	micro := func(limit int64) string { return decimal.New(1+rnd.Int64N(limit), -6).String() }
	p.feeSince(f0.tenant, "*", "0.777777", hoursAgo(40))
	p.feeSince(f0.tenant, "BIG", "900", hoursAgo(40))
	p.feeSince(f0.tenant, "FREE", "0", hoursAgo(40))
	var tickets []string
	refusals := map[int]bool{http.StatusOK: true, http.StatusCreated: true, http.StatusBadRequest: true, http.StatusConflict: true, http.StatusUnprocessableEntity: true}
	for step := range 60 {
		var fns []func() int
		for n := range 4 {
			key := fmt.Sprint(step, "-", n)
			switch pick := rnd.IntN(12); {
			case pick < 4 || len(tickets) == 0:
				trader := []*pgMember{f0, f1, f2, other}[rnd.IntN(4)]
				if trader == f0 {
					trader = f2
				}
				symbol, lots, rebate := []string{"XAUUSD", "BIG", "FREE"}[rnd.IntN(3)], micro(20_000_000), micro(500_000_000)
				fns = append(fns, func() int { trader.sold("t"+key, symbol, lots, rebate, "USD", yesterday()); return 200 })
				tickets = append(tickets, "t"+key)
			case pick < 9:
				ticket := tickets[rnd.IntN(len(tickets))]
				left := p.text(`SELECT COALESCE((SELECT (o.rebate_usd + COALESCE((SELECT SUM(rebate_usd) FROM transactions WHERE original_transaction_id = o.id), 0))::text
					FROM transactions o WHERE o.tenant_id = $1 AND o.external_transaction_id = $2), '1')`, f0.tenant, ticket)
				amount := decimal.RequireFromString(left)
				if rnd.IntN(3) > 0 {
					amount = amount.Div(decimal.NewFromInt(3)).Truncate(6)
				}
				if !amount.IsPositive() {
					continue
				}
				fns = append(fns, func() int { code, _ := f0.clawback("cb"+key, ticket, amount.String(), "USD"); return code })
			case pick < 10:
				symbol, rate := []string{"*", "XAUUSD"}[rnd.IntN(2)], micro(5_000_000)
				fns = append(fns, func() int { code, _ := p.setFee(f0.tenant, symbol, rate); return code })
			case pick < 11:
				fns = append(fns, func() int {
					code, _ := p.call(p.super, http.MethodPost, "/platform-transfers", transferBody("1.5", hexID(64)))
					return code
				})
			default:
				fns = append(fns, func() int {
					code, body := f0.createSettlement(yesterday())
					if code != http.StatusCreated {
						return code
					}
					s := p.decodeSettlement(body)
					if code, _ = p.pay(s.ID, s.OutstandingUsd, "ref-"+s.ID); code != http.StatusOK {
						return code // a recall came between; the settlement stays open
					}
					code, _ = p.release(s.ID)
					return code
				})
			}
		}
		for _, code := range parallel(fns...) {
			if !refusals[code] {
				t.Fatal("step", step, "answered", code)
			}
		}
		if step == 40 {
			other.becomes("F2", f1, hoursAgo(1))
			p.splitWaiting()
		}
		p.requireBooks(f0.tenant)
	}
	// Close what is open, and recall everything: nothing may be left of any trade.
	for _, ticket := range tickets {
		left := p.text(`SELECT (o.rebate_usd + COALESCE((SELECT SUM(rebate_usd) FROM transactions WHERE original_transaction_id = o.id), 0))::text
			FROM transactions o WHERE o.tenant_id = $1 AND o.external_transaction_id = $2 AND o.status = 'PROCESSED' UNION ALL SELECT '0' LIMIT 1`, f0.tenant, ticket)
		if amount := decimal.RequireFromString(left); amount.IsPositive() {
			f0.recalled("end-"+ticket, ticket, amount.String())
		}
	}
	p.requireBooks(f0.tenant)
	p.splitWaiting()
	equal(t, "0", p.text(`SELECT trim_scale(COALESCE(SUM(c.commission_amount), 0))::text FROM commission_transactions c JOIN transactions t ON t.id = c.transaction_id
		LEFT JOIN transactions o ON o.id = t.original_transaction_id WHERE c.tenant_id = $1 AND COALESCE(o.status, t.status) = 'PROCESSED'`, f0.tenant))
	equal(t, "0", p.text(`SELECT trim_scale(SUM(platform_fee_usd))::text FROM transactions WHERE tenant_id = $1`, f0.tenant))
}

// These are the statements of a server older than the platform fee. They must fail instead of breaking the books.
func TestPG_AnOldServerCannotSkipThePlatformFee(t *testing.T) {
	p := newPgEnv(t)
	f0, _, f2 := p.branch()
	p.feeSince(f0.tenant, "XAUUSD", "1", hoursAgo(40))
	f2.sold("t", "XAUUSD", "125", "1000", "USD", yesterday())
	s := f0.settlement()
	for _, sql := range []string{
		`UPDATE broker_settlements SET status = 'RELEASED', released_at = NOW() WHERE id = (SELECT settlement_id FROM transactions WHERE tenant_id = $1 AND external_transaction_id = 't')`,
		`INSERT INTO transactions (tenant_id, trading_account_id, external_transaction_id, type, symbol, lots, close_time, rebate_amount, rebate_usd, status, original_transaction_id)
			SELECT tenant_id, trading_account_id, 'old', 'CLAWBACK', symbol, lots, close_time, -500, -500, 'PROCESSED', id FROM transactions WHERE tenant_id = $1 AND external_transaction_id = 't'`,
	} {
		if _, err := p.db.Exec(t.Context(), sql, f0.tenant); err == nil || !strings.Contains(err.Error(), "P0001") {
			t.Errorf("not refused: %v", err)
		}
	}
	p.approve(s.ID, s.OutstandingUsd, "ref")
	p.requireBooks(f0.tenant)
}

func TestPG_TheFeeUsesTheStoredLots(t *testing.T) {
	p := newPgEnv(t)
	f0, _, f2 := p.branch()
	p.feeSince(f0.tenant, "XAUUSD", "100", hoursAgo(40))
	f2.sold("up", "XAUUSD", "0.005", "10", "USD", yesterday())
	f2.sold("down", "XAUUSD", "0.004", "10", "USD", yesterday())
	equal(t, "1 100 true", p.feeOf(f0.tenant, "up"))
	equal(t, "0 100 false", p.feeOf(f0.tenant, "down"))
	p.requireBooks(f0.tenant)
}
