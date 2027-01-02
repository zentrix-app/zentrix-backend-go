//go:build pgintegration

package http

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/admin-svc/internal/repository"
)

type tx struct {
	ref, kind, usd   string
	closed, received time.Time
	settlement       *uuid.UUID
	status           string
}

func (v *env) record(n tenant, list ...tx) {
	v.t.Helper()
	for _, x := range list {
		if x.kind == "" {
			x.kind = "TRADE"
		}
		if x.status == "" {
			x.status = "PROCESSED"
		}
		if x.received.IsZero() {
			x.received = x.closed
		}
		v.exec(`INSERT INTO transactions (tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type, symbol, lots, close_time,
			rebate_amount, rebate_usd, status, received_at, settlement_id) VALUES ($1, $2, $3, $4, $5, 'EURUSD', 1, $6, $7, $7, $8, $9, $10)`,
			n.id, n.member, n.account, x.ref, x.kind, x.closed, x.usd, x.status, x.received, x.settlement)
	}
}

func (v *env) statement(n tenant, date, status string, lines ...[3]string) {
	v.t.Helper()
	v.exec(`INSERT INTO broker_statements (tenant_id, statement_date, source, status, lines_total, lines_accepted) VALUES ($1, $2::date, 'PULL', $3, $4, $4)`, n.id, date, status, len(lines))
	for _, l := range lines {
		v.exec(`INSERT INTO broker_statement_lines (tenant_id, kind, ref, statement_date, amount_usd, updated_at) VALUES ($1, $2, $3, $4::date, $5, $4::date)`, n.id, l[0], l[1], date, l[2])
	}
}

func (v *env) settlement(n tenant, cutoff time.Time, status string, paid ...string) *uuid.UUID {
	v.t.Helper()
	id := uuid.New()
	v.exec(`INSERT INTO broker_settlements (id, tenant_id, cutoff, status, released_at, created_by) VALUES ($1, $2, $3, $4::text, CASE WHEN $4::text = 'RELEASED' THEN $3::timestamptz END, $5)`,
		id, n.id, cutoff, status, v.someAdmin())
	for _, p := range paid {
		v.exec(`INSERT INTO broker_settlement_payments (settlement_id, tenant_id, amount_usd, reference, paid_at, recorded_by) VALUES ($1, $2, $3, $4, $5, $6)`,
			id, n.id, p, uuid.NewString(), cutoff, v.someAdmin())
	}
	return &id
}

// refs lists "kind ref" of a difference list in order.
func refs(list any) string {
	var out []string
	for _, x := range list.([]any) {
		out = append(out, x.(obj)["kind"].(string)+" "+x.(obj)["ref"].(string))
	}
	return strings.Join(out, ", ")
}

// moneyBook seeds one broker around the statement of 2026-03-10 (UTC): a late trade, clawbacks before and after a
// settlement, a wrong amount, a missing trade and rows the statement does not know.
func (v *env) moneyBook() (tenant, time.Time) {
	n := v.tenant()
	day := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	open, over, done := v.settlement(n, day, "OPEN", "30", "20"), v.settlement(n, day.AddDate(0, 0, -5), "OPEN", "8"), v.settlement(n, day.AddDate(0, 0, -9), "RELEASED", "100")
	at := func(d time.Duration) time.Time { return day.Add(d) }
	v.record(n,
		tx{ref: "PAID", usd: "100", closed: day.AddDate(0, 0, -10), settlement: done},
		tx{ref: "OVER", usd: "5", closed: day.AddDate(0, 0, -6), settlement: over},
		tx{ref: "S1", usd: "40", closed: at(-48 * time.Hour), settlement: open},
		tx{ref: "S2", usd: "60.001", closed: at(-47 * time.Hour), settlement: open},
		// Recalled while its trade's settlement was open, so it lowers what that settlement expects
		tx{ref: "CB1", kind: "CLAWBACK", usd: "-4", closed: at(-48 * time.Hour), received: at(26 * time.Hour), settlement: open},
		tx{ref: "OK", usd: "10", closed: at(time.Hour)},
		tx{ref: "WRONG", usd: "19.5", closed: at(2 * time.Hour)},
		// Closed before the open settlement's cutoff but arrived after it was made
		tx{ref: "LATE", usd: "6", closed: at(-time.Hour), received: at(27 * time.Hour)},
		tx{ref: "EXTRA", usd: "3", closed: at(23*time.Hour + 59*time.Minute)},
		tx{ref: "CB2", kind: "CLAWBACK", usd: "-1.5", closed: day.AddDate(0, 0, -10), received: at(5 * time.Hour)},
		tx{ref: "PENDING", usd: "77", closed: at(3 * time.Hour), status: "PENDING"},
		tx{ref: "NEXT", usd: "0.5", closed: at(24 * time.Hour)})
	v.statement(n, "2026-03-10", "PROCESSED", [3]string{"TRADE", "OK", "10"}, [3]string{"TRADE", "WRONG", "20"}, [3]string{"TRADE", "GONE", "7"},
		[3]string{"TRADE", "LATE", "6"}, [3]string{"CLAWBACK", "CB1", "4"})
	v.exec(`INSERT INTO wallet_accounts (tenant_id, tenant_user_id, held_balance) VALUES ($1, $2, 12.5)`, n.id, n.member)
	return n, day
}

func TestPG_ReceivablesFollowSettlementsAndClawbacks(t *testing.T) {
	v := newEnv(t)
	n, day := v.moneyBook()
	r := v.want(200, v.super, "GET", "/receivables?tenant_id="+n.id.String(), nil).list()[0].(obj)
	// 10 + 19.5 + 6 + 3 + 0.5 - 1.5
	v.money("unsettled", r["unsettled_usd"], "37.5")
	v.money("open expected", r["open_expected_usd"], "101.001") // 40 + 60.001 - 4, and 5
	v.money("open paid", r["open_paid_usd"], "58")
	// 96.001 - 50 rounded up to a payable cent; the 3 overpaid elsewhere do not reduce it
	v.money("outstanding", r["outstanding_usd"], "46.01")
	v.money("held", r["held_usd"], "12.5")
	v.money("credit", r["credit_usd"], "0")
	// The clawback without a settlement keeps the close time of its trade
	if got, _ := time.Parse(time.RFC3339, r["oldest_unsettled_close_time"].(string)); !got.Equal(day.AddDate(0, 0, -10)) {
		t.Errorf("oldest unsettled = %v", r["oldest_unsettled_close_time"])
	}

	list := v.want(200, v.super, "GET", "/settlements?status=open&tenant_id="+n.id.String(), nil)
	s := find(list.data, "expected_usd", "96.001")
	if len(list.list()) != 2 || s == nil {
		t.Fatalf("open settlements = %s", list.raw)
	}
	v.money("paid", s["paid_usd"], "50")
	v.money("settlement outstanding", s["outstanding_usd"], "46.01")
	if s["trade_count"] != 2.0 || s["clawback_count"] != 1.0 || len(s["payments"].([]any)) != 2 || s["released_at"] != nil {
		t.Errorf("settlement = %v", s)
	}
	if all := v.want(200, v.super, "GET", "/settlements?page_size=1&tenant_id="+n.id.String(), nil); len(all.list()) != 1 || !strings.Contains(all.raw, `"total_items":3`) {
		t.Errorf("paged settlements = %s", all.raw)
	}
	v.want(400, v.super, "GET", "/settlements?status=PAID", nil)
}

// Trades are split as wallet-svc does: each cut is truncated to 6 places and the role above keeps the rest.
func TestPG_SettlementSaysWhoGetsTheMoney(t *testing.T) {
	v := newEnv(t)
	n := v.tenant()
	day := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	dec := decimal.RequireFromString
	add := func(settlement *uuid.UUID, original *uuid.UUID, usd, r1, r2 string, held bool) *uuid.UUID {
		t.Helper()
		id, p, kind := uuid.New(), dec(usd), "TRADE"
		if original != nil {
			kind = "CLAWBACK"
		}
		v.exec(`INSERT INTO transactions (id, tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type, original_transaction_id, symbol, lots, close_time,
			rebate_amount, rebate_usd, status, settlement_id) VALUES ($1, $2, $3, $4, $5, $6, $7, 'EURUSD', 1, $8, $9, $9, 'PROCESSED', $10)`,
			id, n.id, n.member, n.account, id.String(), kind, original, day.AddDate(0, 0, -1), usd, settlement)
		branch := p.Mul(dec(r1)).Shift(-2).Truncate(6)
		trader := branch.Mul(dec(r2)).Shift(-2).Truncate(6)
		for role, amount := range map[string]decimal.Decimal{"F0": p.Sub(branch), "F1": branch.Sub(trader), "F2": trader} {
			if !amount.IsZero() {
				v.exec(`INSERT INTO commission_transactions (tenant_id, transaction_id, beneficiary_tenant_user_id, role, base_amount, commission_amount, held)
					VALUES ($1, $2, $3, $4, $5, $6, $7)`, n.id, id, n.member, role, usd, amount, held)
			}
		}
		return &id
	}
	check := func(id *uuid.UUID, want map[string]string) {
		t.Helper()
		s := find(v.want(200, v.super, "GET", "/settlements?tenant_id="+n.id.String(), nil).data, "id", id.String())
		shares, sum := s["shares"].(obj), decimal.Zero
		for _, role := range []string{"f0_usd", "f1_usd", "f2_usd"} {
			v.money(role, shares[role], want[role])
			sum = sum.Add(dec(shares[role].(string)))
		}
		v.money("the three parts", s["expected_usd"], sum.String())
		for _, key := range []string{"expected_usd", "release_usd", "already_available_usd", "recalled_released_usd"} {
			v.money(key, s[key], want[key])
		}
	}

	open := v.settlement(n, day, "OPEN")
	split := add(open, nil, "100", "70", "40", true)
	add(open, nil, "0.333333", "70", "40", true) // 0.1 + 0.14 + 0.093333
	add(open, nil, "50", "0", "0", true)         // nobody above the trader but the F0
	add(open, split, "-20", "70", "40", true)
	check(open, map[string]string{"f0_usd": "74.1", "f1_usd": "33.74", "f2_usd": "22.493333", "expected_usd": "130.333333",
		"release_usd": "130.333333", "already_available_usd": "0", "recalled_released_usd": "0"})

	// The next settlement nets a recall of money the released one had paid out, and takes a trade from before the holding step
	done := v.settlement(n, day.AddDate(0, 0, 1), "RELEASED", "100")
	paid := add(done, nil, "100", "70", "40", false)
	wallet := uuid.New()
	v.exec(`INSERT INTO wallet_accounts (id, tenant_id, tenant_user_id, available_balance) VALUES ($1, $2, $3, 100)`, wallet, n.id, n.member)
	v.exec(`INSERT INTO wallet_ledgers (tenant_id, wallet_account_id, type, amount, available_before, available_after, pending_before, pending_after, held_before, held_after, reference_type, reference_id)
		VALUES ($1, $2, 'COMMISSION_RELEASE', 100, 0, 100, 0, 0, 100, 0, 'SETTLEMENT', $3)`, n.id, wallet, done)
	next := v.settlement(n, day.AddDate(0, 0, 2), "OPEN")
	add(next, paid, "-20", "70", "40", false)
	add(next, nil, "100", "70", "40", true)
	add(next, nil, "10", "70", "40", false)
	check(done, map[string]string{"f0_usd": "30", "f1_usd": "42", "f2_usd": "28", "expected_usd": "100",
		"release_usd": "100", "already_available_usd": "0", "recalled_released_usd": "0"})
	check(next, map[string]string{"f0_usd": "27", "f1_usd": "37.8", "f2_usd": "25.2", "expected_usd": "90",
		"release_usd": "100", "already_available_usd": "10", "recalled_released_usd": "20"})
}

func TestPG_CarriedCreditPaysLaterSettlements(t *testing.T) {
	v := newEnv(t)
	n := v.tenant()
	day := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	settle := func(ref, expected, carried, status string, after int, paid ...string) {
		t.Helper()
		id := v.settlement(n, day.AddDate(0, 0, after), status, paid...)
		v.exec(`UPDATE broker_settlements SET carried_usd = $2 WHERE id = $1`, id, carried)
		v.record(n, tx{ref: ref, usd: expected, closed: day.AddDate(0, 0, after-1), settlement: id})
	}
	row := func() obj {
		return v.want(200, v.super, "GET", "/receivables?tenant_id="+n.id.String(), nil).list()[0].(obj)
	}
	settle("A", "100", "0", "RELEASED", 0, "170") // overpaid by 70
	v.money("credit before use", row()["credit_usd"], "70")
	settle("B", "30", "30", "RELEASED", 1)
	settle("C", "40", "15", "OPEN", 2, "5.5")
	settle("D", "20", "20", "OPEN", 3)
	for range 2 { // the second read reuses the released sums
		r := row()
		v.money("credit", r["credit_usd"], "5")
		v.money("outstanding", r["outstanding_usd"], "19.5")
		v.money("open expected", r["open_expected_usd"], "60")
	}
	list := v.want(200, v.super, "GET", "/settlements?tenant_id="+n.id.String(), nil).data
	for expected, want := range map[string][2]string{"40": {"15", "19.5"}, "20": {"20", "0"}, "30": {"30", "0"}, "100": {"0", "0"}} {
		s := find(list, "expected_usd", expected)
		v.money("carried into "+expected, s["carried_usd"], want[0])
		v.money("outstanding of "+expected, s["outstanding_usd"], want[1])
	}
	// The settlement that needs money waits for the broker, the one covered by credit for a super admin
	v.at("2026-03-14 12:00")
	found := func(token, kind string) (out []obj) {
		for _, x := range v.want(200, token, "GET", "/notices?tenant_id="+n.id.String(), nil).list() {
			if o := x.(obj); strings.HasPrefix(o["key"].(string), kind+":") {
				out = append(out, o)
			}
		}
		return out
	}
	if due := found(v.super, "settlement"); len(due) != 1 || !strings.Contains(due[0]["detail"].(string), "19.50") {
		t.Errorf("settlement notices = %v", due)
	}
	covered := find(list, "expected_usd", "20")
	ready := found(v.super, "release")
	if len(ready) != 1 || ready[0]["href"] != "/settlements?settlement="+covered["id"].(string) || !strings.Contains(ready[0]["detail"].(string), "20.00") {
		t.Errorf("release notices = %v", ready)
	}
	if got := found(v.admin("OPERATOR", false, n.id), "release"); len(got) != 0 {
		t.Errorf("an operator cannot release, yet is told to: %v", got)
	}
	// One more trade recorded into it: no longer covered, so nothing to approve
	id := uuid.MustParse(covered["id"].(string))
	v.record(n, tx{ref: "D2", usd: "0.01", closed: day, settlement: &id})
	if got := found(v.super, "release"); len(got) != 0 {
		t.Errorf("an underpaid settlement is offered for release: %v", got)
	}
}

func TestPG_ReconciliationFindsEveryDifference(t *testing.T) {
	v := newEnv(t)
	n, _ := v.moneyBook()
	get := func(date string) obj {
		t.Helper()
		return v.want(200, v.super, "GET", "/reconciliation?tenant_id="+n.id.String()+"&date="+date, nil).list()[0].(obj)
	}
	sums := func(side any, trades, clawbacks float64, rebate, clawback string) {
		t.Helper()
		s := side.(obj)
		if s["trades"] != trades || s["clawbacks"] != clawbacks {
			t.Errorf("counts = %v, want %v and %v", s, trades, clawbacks)
		}
		v.money("rebate", s["rebate_usd"], rebate)
		v.money("clawback", s["clawback_usd"], clawback)
	}
	r := get("2026-03-10")
	sums(r["statement"], 4, 1, "43", "4")
	sums(r["recorded"], 5, 2, "115.5", "5.5") // OK, WRONG, LATE, EXTRA and PENDING, which waits for its trader's place; CB1, CB2
	if refs(r["missing"]) != "TRADE GONE" || refs(r["mismatched"]) != "TRADE WRONG" || refs(r["not_in_statement"]) != "TRADE PENDING, TRADE EXTRA, CLAWBACK CB2" {
		t.Errorf("differences: missing %q, mismatched %q, not in statement %q", refs(r["missing"]), refs(r["mismatched"]), refs(r["not_in_statement"]))
	}
	m := r["mismatched"].([]any)[0].(obj)
	v.money("statement side", m["statement_usd"], "20")
	v.money("recorded side", m["recorded_usd"], "19.5")
	if c := r["counts"].(obj); c["missing"] != 1.0 || c["mismatched"] != 1.0 || c["not_in_statement"] != 3.0 || r["ok"] != false || r["statement_status"] != "PROCESSED" {
		t.Errorf("report = %v", r)
	}

	// The late trade closed on the 9th but the statement of the 10th lists it, so the 9th has nothing to explain
	if r := get("2026-03-09"); r["statement_status"] != nil || r["ok"] != false || r["counts"].(obj)["not_in_statement"] != 0.0 {
		t.Errorf("9 March = %v", r)
	}

	// Everything explained: the day balances
	v.exec(`UPDATE transactions SET rebate_usd = 20 WHERE tenant_id = $1 AND external_transaction_id = 'WRONG'`, n.id)
	v.record(n, tx{ref: "GONE", usd: "7", closed: time.Date(2026, 3, 10, 4, 0, 0, 0, time.UTC)})
	for _, l := range [][3]string{{"TRADE", "EXTRA", "3"}, {"TRADE", "PENDING", "77"}, {"CLAWBACK", "CB2", "1.5"}} {
		v.exec(`INSERT INTO broker_statement_lines (tenant_id, kind, ref, statement_date, amount_usd) VALUES ($1, $2, $3, '2026-03-10', $4)`, n.id, l[0], l[1], l[2])
	}
	if r := get("2026-03-10"); r["ok"] != true || fmt.Sprint(r["statement"]) != fmt.Sprint(r["recorded"]) {
		t.Errorf("balanced day = %v", r)
	}
	// Lists stop at 100 lines, counts do not
	v.exec(`INSERT INTO broker_statement_lines (tenant_id, kind, ref, statement_date, amount_usd) SELECT $1, 'TRADE', 'M' || i, '2026-03-10', i FROM generate_series(1, 130) i`, n.id)
	r = get("2026-03-10")
	if len(r["missing"].([]any)) != 100 || r["counts"].(obj)["missing"] != 130.0 || r["missing"].([]any)[0].(obj)["ref"] != "M130" {
		t.Errorf("capped list has %d rows, counts %v", len(r["missing"].([]any)), r["counts"])
	}
	v.want(400, v.super, "GET", "/reconciliation?date=10-03-2026", nil)
}

func TestPG_Notices(t *testing.T) {
	v := newEnv(t)
	v.at("2026-03-11 12:00") // Wednesday, 05:00 UTC
	// Other tests share the database, and a transfer of an unknown sender concerns the whole platform
	v.exec(`UPDATE broker_deposits SET ignored_at = NOW() WHERE tenant_id IS NULL`)
	n, day := v.moneyBook()
	v.exec(`UPDATE tenants SET status = 'ACTIVE' WHERE id = $1`, n.id)
	sub := v.admin("TENANT", false, n.id)
	kinds := func(token string) map[string]obj {
		t.Helper()
		// Monitoring refreshes the checks that requests reuse
		if _, err := v.h.PlatformNotices(context.Background()); err != nil {
			t.Fatal(err)
		}
		out := map[string]obj{}
		for _, x := range v.want(200, token, "GET", "/notices?tenant_id="+n.id.String(), nil).list() {
			o := x.(obj)
			if o["tenant_id"] != nil && o["tenant_id"] != n.id.String() {
				t.Errorf("notice of another tenant: %v", o)
			}
			key := strings.Split(o["key"].(string), ":")
			if len(key) > 2 && key[0] != "quota" {
				key = key[:1]
			}
			out[strings.Replace(strings.Join(key, ":"), ":"+n.id.String(), "", 1)] = o
		}
		return out
	}
	has := func(got map[string]obj, want ...string) {
		t.Helper()
		for _, k := range want {
			if got[k] == nil {
				t.Errorf("no %s notice in %v", k, got)
			}
		}
		if len(got) != len(want) {
			t.Errorf("%d notices %v, want %v", len(got), got, want)
		}
	}
	// The overpaid settlement only waits for approval and the other one is 1 day past its cutoff; the last trade came 2 hours ago
	got := kinds(v.super)
	has(got, "reconciliation", "release")
	if r := got["reconciliation"]; r["level"] != "critical" || r["href"] != "/reconciliation?date=2026-03-10" {
		t.Errorf("reconciliation notice = %v", r)
	}

	// The same facts five hours later: no new trade for more than 6 hours
	v.exec(`UPDATE transactions SET received_at = received_at - INTERVAL '10 hours' WHERE tenant_id = $1`, n.id)
	has(kinds(v.super), "reconciliation", "release", "silent")
	v.at("2026-03-15 12:00") // Sunday: the market is closed, but the statement of Saturday is due
	has(kinds(v.super), "reconciliation", "release", "statement")
	v.at("2026-03-15 09:00") // 02:00 UTC, the puller has only started
	has(kinds(v.super), "reconciliation", "release")
	v.statement(n, "2026-03-14", "FAILED")
	has(kinds(v.super), "reconciliation", "release", "statement")

	v.at("2026-03-18 12:00")
	v.statement(n, "2026-03-17", "PROCESSED")
	v.record(n, tx{ref: "FRESH", usd: "0", closed: day.AddDate(0, 0, 8)})
	v.exec(`INSERT INTO ingest_failures (tenant_id, source, kind, ref, payload, reason, status) VALUES ($1, 'WALLET', 'TRADE', 'A', '{}', 'r', 'OPEN'), ($1, 'WALLET', 'TRADE', 'B', '{}', 'r', 'IGNORED')`, n.id)
	v.exec(`INSERT INTO statement_submissions (tenant_id, statement_date, payload, trade_count, clawback_count, rebate_total_usd, clawback_total_usd, submitted_by) VALUES ($1, '2026-03-16', '{}', 0, 0, 0, 0, $2)`, n.id, v.someAdmin())
	v.exec(`INSERT INTO invoices (number, tenant_id, period_start, period_end, total_usd, status, issued_at, due_at) VALUES ($1, $2, '2026-01-01', '2026-02-01', 5, 'SENT', '2026-02-01', '2026-02-15')`, "N-"+n.code, n.id)
	v.subscribe(n, obj{"plan_id": v.planWith(obj{"members": 1, "trades": 1000}), "cycle": "MONTHLY"})
	v.exec(`UPDATE tenant_users SET created_at = '2026-01-01' WHERE tenant_id = $1`, n.id)
	uw := uuid.New()
	v.exec(`INSERT INTO user_wallets (id, tenant_id, tenant_user_id, wallet_address) VALUES ($1, $2, $3, '0x3996d1e25b279a7e48e2fa831813a61866c66eb7')`, uw, n.id, n.member)
	v.exec(`INSERT INTO withdrawals (tenant_id, tenant_user_id, wallet_account_id, user_wallet_id, amount, receive_amount, wallet_address, status, idempotency_key, requested_at)
		SELECT $1, $2, id, $3, 10, 9.8, '0x3996d1e25b279a7e48e2fa831813a61866c66eb7', 'PENDING_APPROVAL', 'k', '2026-03-16' FROM wallet_accounts WHERE tenant_user_id = $2`, n.id, n.member, uw)
	low := decimal.NewFromInt(-1)
	v.vaultUSDT = &low
	broker := []string{"settlement", "ingest", "invoice", "quota:members", "withdrawal"}
	got = kinds(v.super)
	has(got, append(broker, "vault", "submission", "release")...)
	if got["quota:members"]["level"] != "critical" || got["vault"]["level"] != "critical" || got["vault"]["tenant_id"] != nil {
		t.Errorf("levels = %v", got)
	}
	if d := got["settlement"]["detail"].(string); !strings.Contains(d, "09/03/2026") || !strings.Contains(d, "46.01") {
		t.Errorf("settlement detail = %s", d)
	}
	has(kinds(sub), broker...)

	// Between monitoring runs a request reuses the scans, so it still shows the member quota after an upgrade
	v.exec(`UPDATE plans SET limits = '{}' WHERE id = (SELECT plan_id FROM subscriptions WHERE tenant_id = $1)`, n.id)
	if raw := v.want(200, sub, "GET", "/notices", nil).raw; !strings.Contains(raw, "quota:") {
		t.Error("the request repeated the expensive checks")
	}
	v.at("2026-03-18 12:11")
	if raw := v.want(200, sub, "GET", "/notices", nil).raw; strings.Contains(raw, "quota:") {
		t.Error("the reused result never expires")
	}
}

func (v *env) planWith(limits obj) string {
	v.t.Helper()
	return v.want(201, v.super, "POST", "/plans", obj{"tier": "GROWTH", "name": "L", "monthly_price_usd": "1", "revenue_share_pct": "0", "limits": limits}).obj()["id"].(string)
}

func TestPG_SolvencyWithoutAReadableVault(t *testing.T) {
	v := newEnv(t)
	if s := v.want(200, v.super, "GET", "/solvency", nil).obj(); s["vault_usdt"] != nil || s["covered"] != false {
		t.Errorf("solvency = %v", s)
	}
	for amount, covered := range map[int64]bool{-1: false, 1_000_000_000_000_000: true} {
		usdt := decimal.NewFromInt(amount)
		v.vaultUSDT = &usdt
		s := v.want(200, v.super, "GET", "/solvency", nil).obj()
		if s["covered"] != covered || s["vault_usdt"] != usdt.String() {
			t.Errorf("solvency at %d = %v", amount, s)
		}
	}
}

// Every mounted route is called with a broker's own account: the ones below show its tenant only, all others refuse it.
func TestPG_TenantAccountSeesOnlyItsBroker(t *testing.T) {
	v := newEnv(t)
	mine, other := v.tenant(), v.tenant()
	plan := v.plan("10", "5")
	for _, n := range []tenant{mine, other} {
		v.fill(n, plan, time.Now())
		v.exec(`UPDATE withdrawals SET reviewed_by = $2, approved_by = $2 WHERE tenant_id = $1`, n.id, v.someAdmin())
		v.exec(`UPDATE tenant_users SET status_reason = 'internal note' WHERE tenant_id = $1`, n.id)
	}
	secret := v.want(201, v.super, "POST", "/plans", obj{"tier": "ENTERPRISE", "name": "Negotiated", "monthly_price_usd": "1", "revenue_share_pct": "0", "is_public": false}).obj()["id"].(string)
	broker := v.admin("TENANT", false, mine.id)
	const base = "/api/v1/admin"
	lists := []string{"/tenants", "/members", "/trading-accounts/unowned", "/trades", "/withdrawals", "/statements", "/analytics", "/agents", "/subscriptions",
		"/usage", "/invoices", "/settlements", "/receivables", "/reconciliation", "/ingest-failures", "/notices", "/settlement-automation", "/deposits"}
	allowed := map[string]bool{"/tenants/:id": true, "/tenants/:id/broker-tree": true, "/invoices/:id": true, "/withdrawals/summary": true, "/activity": true, "/plans": true}
	hidden := []string{other.id.String(), other.code, other.member.String(), v.someAdmin().String(), "internal note", "payload"}
	for _, path := range lists {
		allowed[path] = true
		r := v.want(200, broker, "GET", path, nil)
		if !strings.Contains(r.raw, mine.id.String()) && !strings.Contains(r.raw, mine.code) {
			t.Errorf("%s hides the broker's own data: %.300s", path, r.raw)
		}
		for _, leak := range hidden {
			if strings.Contains(r.raw, leak) {
				t.Errorf("%s leaks %q", path, leak)
			}
		}
		v.want(403, broker, "GET", path+"?tenant_id="+other.id.String(), nil)
	}
	fill := strings.NewReplacer(":id", mine.id.String(), ":tenantId", mine.id.String(), ":key", "withdrawals")
	refused := 0
	for _, r := range v.e.Routes() {
		path := strings.TrimPrefix(r.Path, base)
		if path == r.Path || r.Method == "echo_route_not_found" || (r.Method == "GET" && allowed[path]) {
			continue
		}
		refused++
		v.want(403, broker, r.Method, fill.Replace(path), obj{})
	}
	if refused < 15 {
		t.Errorf("only %d refused routes were checked", refused)
	}

	v.want(200, broker, "GET", "/tenants/"+mine.id.String(), nil)
	v.want(403, broker, "GET", "/tenants/"+other.id.String(), nil)
	for _, path := range []string{"/withdrawals/summary", "/activity"} {
		v.want(403, broker, "GET", path+"?tenant_id="+other.id.String(), nil)
	}
	if s := v.want(200, broker, "GET", "/withdrawals/summary", nil).list(); len(s) != 1 || s[0].(obj)["count"] != 1.0 {
		t.Errorf("summary = %v", s)
	}
	if a := v.want(200, broker, "GET", "/activity", nil).obj(); a["trades"] != 1.0 {
		t.Errorf("activity = %v", a["trades"])
	}

	// A draft is not the broker's business until it is sent
	invoice := func(code, status string) string {
		return find(v.want(200, v.super, "GET", "/invoices?tenant_id="+code, nil).data, "status", status)["id"].(string)
	}
	list := v.want(200, broker, "GET", "/invoices", nil).list()
	if len(list) != 1 || list[0].(obj)["status"] != "SENT" {
		t.Errorf("invoices = %v", list)
	}
	draft := invoice(mine.id.String(), "DRAFT")
	v.want(404, broker, "GET", "/invoices/"+draft, nil)
	v.want(200, v.super, "POST", "/invoices/"+draft+"/void", nil)
	v.want(404, broker, "GET", "/invoices/"+draft, nil)
	if list := v.want(200, broker, "GET", "/invoices", nil); strings.Contains(list.raw, draft) {
		t.Errorf("a draft voided before it was sent is shown: %s", list.raw)
	}
	v.want(403, broker, "GET", "/invoices/"+invoice(other.id.String(), "SENT"), nil)
	if r := v.want(200, broker, "GET", "/invoices/"+invoice(mine.id.String(), "SENT"), nil); strings.Contains(r.raw, v.someAdmin().String()) || r.obj()["revenue_share_check"] != nil {
		t.Errorf("invoice detail = %s", r.raw)
	}

	// Its own negotiated plan is visible, another broker's is not
	if find(v.want(200, broker, "GET", "/plans", nil).data, "id", secret) != nil {
		t.Error("a private plan is shown")
	}
	v.exec(`UPDATE plans SET is_public = FALSE WHERE id = $1`, plan)
	if p := find(v.want(200, broker, "GET", "/plans", nil).data, "id", plan); p == nil || p["tenant_count"] != 1.0 {
		t.Errorf("own plan = %v", p)
	}

	// Operators keep the full view
	op := v.admin("OPERATOR", false, mine.id)
	w := v.want(200, op, "GET", "/withdrawals", nil).list()[0].(obj)
	if p := w["payout"].(obj); w["approved_by"] == nil || p["queue_reason"] != "VAULT_FUNDS" || p["next_attempt_at"] == nil {
		t.Errorf("withdrawal for operator = %v", w)
	}
	v.exec(`UPDATE payout_transactions SET status = 'BROADCAST', tx_hash = '0xab', chain_id = 97, send_error = 'NO_GAS' WHERE tenant_id = $1`, mine.id)
	if p := v.want(200, op, "GET", "/withdrawals", nil).list()[0].(obj)["payout"].(obj); p["chain_id"] != 97.0 || p["send_error"] != "NO_GAS" {
		t.Errorf("refused transfer = %v", p)
	}
	if m := v.want(200, op, "GET", "/members", nil).list()[0].(obj); m["status_reason"] != "internal note" || m["held_balance"] != "0" {
		t.Errorf("member for operator = %v", m)
	}
}

func TestPG_IngestFailureFilters(t *testing.T) {
	v := newEnv(t)
	n := v.tenant()
	v.exec(`INSERT INTO ingest_failures (tenant_id, source, kind, ref, statement_date, payload, reason, status) VALUES
		($1, 'STATEMENT', 'TRADE', 'A', '2026-03-10', '{}', 'r', 'OPEN'), ($1, 'STATEMENT', 'TRADE', 'B', '2026-03-11', '{}', 'r', 'OPEN'),
		($1, 'WALLET', 'CLAWBACK', 'C', NULL, '{}', 'r', 'RESOLVED')`, n.id)
	for query, want := range map[string]int{"": 3, "&status=open": 2, "&source=wallet": 1, "&date=2026-03-10": 1, "&status=RESOLVED&source=STATEMENT": 0} {
		if got := v.want(200, v.super, "GET", "/ingest-failures?tenant_id="+n.id.String()+query, nil).list(); len(got) != want {
			t.Errorf("%q: %d rows, want %d", query, len(got), want)
		}
	}
	for _, bad := range []string{"status=NOPE", "source=FTP", "date=yesterday"} {
		v.want(400, v.super, "GET", "/ingest-failures?"+bad, nil)
	}
}

func TestPG_SendInvoiceQueuesOneEmail(t *testing.T) {
	v := newEnv(t)
	plan := v.plan("100", "0")
	v.at("2018-05-05 00:00")
	with, without := v.tenant(), v.tenant()
	v.exec(`UPDATE tenants SET billing_email = 'bill@broker.test' WHERE id = $1`, with.id)
	for _, n := range []tenant{with, without} {
		v.subscribe(n, obj{"plan_id": plan, "cycle": "MONTHLY"})
	}
	v.at("2018-06-01 00:00")
	created := v.want(200, v.super, "POST", "/invoices/generate", obj{"month": "2018-05"}).obj()["created"]
	id := func(n tenant) string { return find(created, "tenant_id", n.id.String())["id"].(string) }
	r := v.want(200, v.super, "POST", "/invoices/"+id(with)+"/send", nil).obj()
	if r["emailed"] != true || r["status"] != "SENT" || r["number"] == nil {
		t.Errorf("sent = %v", r)
	}
	v.want(409, v.super, "POST", "/invoices/"+id(with)+"/send", nil)
	if r := v.want(200, v.super, "POST", "/invoices/"+id(without)+"/send", nil).obj(); r["emailed"] != false {
		t.Errorf("sent without an address = %v", r)
	}
	queued := func(inv string) int {
		return v.count(`SELECT COUNT(*) FROM outbox_messages WHERE key = $1 AND service = 'wallet-svc-notifications' AND topic = 'notification-events'`, inv)
	}
	if queued(id(with)) != 1 || queued(id(without)) != 0 {
		t.Errorf("queued %d and %d emails, want 1 and 0", queued(id(with)), queued(id(without)))
	}
	var payload string
	if err := v.pool.QueryRow(context.Background(), `SELECT convert_from(payload, 'UTF8') FROM outbox_messages WHERE key = $1`, id(with)).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"channel":"EMAIL"`, `"template":"INVOICE_ISSUED"`, `"recipient":"bill@broker.test"`, `"period":"05/2018"`, `"total_usd":"100.00"`, `"due_at":"15/06/2018"`, r["number"].(string), "100.00 USD"} {
		if !strings.Contains(payload, want) {
			t.Errorf("email misses %s: %s", want, payload)
		}
	}
	if repository.InvoiceSent != r["status"] {
		t.Errorf("status = %v", r["status"])
	}
}
