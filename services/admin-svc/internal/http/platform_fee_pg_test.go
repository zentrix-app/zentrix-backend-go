//go:build pgintegration

package http

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
)

// feeTrade books a transaction whose members split usd - fee as wallet-svc does, at R1 = 70% and R2 = 40%.
func (v *env) feeTrade(n tenant, ref, usd, fee string, settlement, original *uuid.UUID, held bool) *uuid.UUID {
	v.t.Helper()
	id, kind, net := uuid.New(), "TRADE", decimal.RequireFromString(usd).Sub(decimal.RequireFromString(fee))
	if original != nil {
		kind = "CLAWBACK"
	}
	v.exec(`INSERT INTO transactions (id, tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type, original_transaction_id, symbol, lots, close_time,
		rebate_amount, rebate_usd, status, settlement_id, f1_tenant_user_id, platform_fee_usd, platform_fee_held, platform_fee_per_lot)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 'XAUUSD', 1, $8, $9, $9, 'PROCESSED', $10, $3, $11, $12, 1)`,
		id, n.id, n.member, n.account, ref, kind, original, time.Now().Add(-time.Hour), usd, settlement, fee, held)
	branch := net.Mul(decimal.RequireFromString("0.7")).Truncate(6)
	trader := branch.Mul(decimal.RequireFromString("0.4")).Truncate(6)
	for role, amount := range map[string]decimal.Decimal{"F0": net.Sub(branch), "F1": branch.Sub(trader), "F2": trader} {
		if !amount.IsZero() {
			v.exec(`INSERT INTO commission_transactions (tenant_id, transaction_id, beneficiary_tenant_user_id, role, base_amount, commission_amount, held)
				VALUES ($1, $2, $3, $4, $5, $6, $7)`, n.id, id, n.member, role, net, amount, held)
		}
	}
	return &id
}

// platformEntry moves the platform wallet and writes its ledger row together, as wallet-svc does.
func (v *env) platformEntry(kind, amount string, tenant, settlement, trade, transfer *uuid.UUID) {
	v.t.Helper()
	v.exec(`WITH w AS (UPDATE platform_wallet SET balance_usd = balance_usd + $2 RETURNING balance_usd)
		INSERT INTO platform_ledgers (type, amount_usd, balance_after, tenant_id, settlement_id, transaction_id, transfer_id)
		SELECT $1, $2, balance_usd, $3, $4, $5, $6 FROM w`, kind, amount, tenant, settlement, trade, transfer)
}

func (v *env) release(settlement *uuid.UUID) {
	v.t.Helper()
	v.exec(`UPDATE transactions SET platform_fee_held = FALSE WHERE settlement_id = $1`, settlement)
	v.exec(`UPDATE commission_transactions SET held = FALSE WHERE transaction_id IN (SELECT id FROM transactions WHERE settlement_id = $1)`, settlement)
	v.exec(`UPDATE broker_settlements SET status = 'RELEASED', released_at = NOW() WHERE id = $1`, settlement)
}

func TestPG_PlatformFeeRatesAndVolume(t *testing.T) {
	v := newEnv(t)
	n, other, now := v.tenant(), v.tenant(), time.Now()
	rate := func(tenant uuid.UUID, symbol, usd string, from time.Time, to any) {
		t.Helper()
		v.exec(`INSERT INTO platform_fee_rates (tenant_id, symbol, usd_per_lot, effective_from, effective_to, created_by) VALUES ($1, $2, $3, $4, $5, $6)`,
			tenant, symbol, usd, from, to, v.someAdmin())
	}
	day := 24 * time.Hour
	rate(n.id, "XAUUSD", "3", now.Add(-9*day), now.Add(-5*day))
	rate(n.id, "XAUUSD", "2", now.Add(-5*day), now.Add(-2*day))
	rate(n.id, "XAUUSD", "1.5", now.Add(-2*day), nil)
	rate(n.id, "BTCUSD", "0", now.Add(-day), nil)
	rate(n.id, "GBPUSD", "7", now.Add(-6*day), now.Add(-3*day)) // ended: the default applies
	rate(other.id, "XAUUSD", "99", now.Add(-day), nil)
	trade := func(n tenant, symbol, lots, usd, currency, status string, ago time.Duration) {
		t.Helper()
		v.exec(`INSERT INTO transactions (tenant_id, trading_account_id, external_transaction_id, symbol, lots, close_time, rebate_amount, rebate_currency, rebate_usd, status)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $7, $9)`, n.id, n.account, uuid.NewString(), symbol, lots, now.Add(-ago), usd, currency, status)
	}
	trade(n, "xauusd", "2", "16", "USD", "PENDING", time.Hour)
	trade(n, "XAUUSD", "150", "12", "USC", "PENDING", time.Hour) // 1.5 standard lots
	trade(n, "XAUUSD", "1000", "1", "USD", "PENDING", 31*day)
	trade(n, "XAUUSD", "1000", "1", "USD", "FAILED", time.Hour)
	trade(n, "BTCUSD", "9", "20", "USD", "PENDING", time.Hour)
	trade(n, "GBPUSD", "1", "8", "USD", "PENDING", time.Hour)
	trade(other, "XAUUSD", "500", "1", "USD", "PENDING", time.Hour)

	path := "/platform-fees?tenant_id=" + n.id.String()
	symbols := func(want ...string) {
		t.Helper()
		var got []string
		for _, x := range v.want(200, v.super, "GET", path, nil).obj()["symbols"].([]any) {
			s := x.(obj)
			got = append(got, fmt.Sprint(s["symbol"], " ", s["lots"], " ", s["rebate_usd"], " ", s["usd_per_lot"]))
		}
		if strings.Join(got, ", ") != strings.Join(want, ", ") {
			t.Errorf("symbols = %q, want %q", got, want)
		}
	}
	symbols("BTCUSD 9 20 0", "XAUUSD 3.5 28 1.5", "GBPUSD 1 8 <nil>")
	rate(n.id, "*", "0.25", now.Add(-day), nil)
	symbols("BTCUSD 9 20 0", "XAUUSD 3.5 28 1.5", "GBPUSD 1 8 0.25")

	var rates []string
	for _, x := range v.want(200, v.super, "GET", path, nil).obj()["rates"].([]any) {
		r := x.(obj)
		rates = append(rates, fmt.Sprint(r["symbol"], " ", r["usd_per_lot"], " ", r["effective_to"] == nil))
		if !strings.Contains(r["created_by"].(string), "@") {
			t.Errorf("created_by = %v, want an email", r["created_by"])
		}
	}
	if got := strings.Join(rates, ", "); got != "* 0.25 true, BTCUSD 0 true, XAUUSD 1.5 true, XAUUSD 2 false, GBPUSD 7 false, XAUUSD 3 false" {
		t.Errorf("rates = %s", got)
	}

	v.want(400, v.super, "GET", "/platform-fees", nil)
	v.want(400, v.super, "GET", "/platform-fees?tenant_id=x", nil)
	if empty := v.want(200, v.super, "GET", "/platform-fees?tenant_id="+uuid.NewString(), nil); !strings.Contains(empty.raw, `"rates":[],"symbols":[]`) {
		t.Errorf("a broker without rates = %s", empty.raw)
	}
}

func TestPG_PlatformWallet(t *testing.T) {
	v := newEnv(t)
	n, other := v.tenant(), v.tenant()
	wallet := func() (obj, map[string]decimal.Decimal) {
		t.Helper()
		w := v.want(200, v.super, "GET", "/platform-wallet", nil).obj()
		sums := map[string]decimal.Decimal{}
		for _, k := range []string{"balance_usd", "held_usd", "earned_usd", "transferred_usd"} {
			sums[k] = decimal.RequireFromString(w[k].(string))
		}
		return w, sums
	}
	_, before := wallet()

	done, open := v.settlement(n, time.Now(), "OPEN", "1000"), v.settlement(n, time.Now().Add(time.Hour), "OPEN")
	paid := v.feeTrade(n, "PAID-"+n.code, "1000", "125", done, nil, true)
	v.release(done)
	v.platformEntry("FEE", "125", &n.id, done, nil, nil)
	v.feeTrade(n, "OPEN", "100", "10", open, nil, true)
	v.feeTrade(n, "WAITS", "50", "2.5", nil, nil, true)
	back := v.feeTrade(n, "BACK-"+n.code, "-200", "-25", nil, paid, false)
	v.platformEntry("CLAWBACK", "-25", &n.id, nil, back, nil)
	v.feeTrade(other, "FREE", "50", "0", nil, nil, false)

	hash := strings.ReplaceAll(uuid.NewString()+uuid.NewString(), "-", "")
	transfer := func(amount, hash string, voided bool) *uuid.UUID {
		t.Helper()
		id := uuid.New()
		v.exec(`INSERT INTO platform_transfers (id, amount_usd, to_address, tx_hash, note, transferred_at, recorded_by) VALUES ($1, $2, '0xabc', $3, 'n', $4, $5)`,
			id, amount, "0x"+hash, time.Now(), v.someAdmin())
		v.platformEntry("TRANSFER", "-"+amount, nil, nil, nil, &id)
		if voided {
			v.exec(`UPDATE platform_transfers SET voided_at = NOW(), voided_by = recorded_by, void_reason = 'typo' WHERE id = $1`, id)
			v.platformEntry("TRANSFER_VOID", amount, nil, nil, nil, &id)
		}
		return &id
	}
	wrong := transfer("40", hash, true)
	right := transfer("60", hash, false) // the hash of a voided transfer is free again

	w, after := wallet()
	for k, want := range map[string]string{"balance_usd": "40", "held_usd": "12.5", "earned_usd": "100", "transferred_usd": "60"} {
		v.money(k+" change", after[k].Sub(before[k]).String(), want)
	}
	v.money("balance", w["balance_usd"], after["earned_usd"].Sub(after["transferred_usd"]).String())
	mine := find(w["tenants"], "tenant_id", n.id.String())
	if mine == nil || mine["tenant_code"] != n.code || mine["tenant_name"] != n.code {
		t.Fatalf("tenants = %v", w["tenants"])
	}
	v.money("tenant earned", mine["earned_usd"], "100")
	v.money("tenant held", mine["held_usd"], "12.5")
	if find(w["tenants"], "tenant_id", other.id.String()) != nil {
		t.Error("a broker without a fee is listed")
	}

	ledger := v.want(200, v.super, "GET", "/platform-wallet/ledger?limit=5", nil)
	var kinds []string
	for _, x := range ledger.list() {
		kinds = append(kinds, x.(obj)["type"].(string))
	}
	if got := strings.Join(kinds, " "); got != "TRANSFER TRANSFER_VOID TRANSFER CLAWBACK FEE" {
		t.Fatalf("ledger = %s", got)
	}
	top, recall, fee := ledger.list()[0].(obj), ledger.list()[3].(obj), ledger.list()[4].(obj)
	v.money("newest balance_after", top["balance_after"], after["balance_usd"].String())
	if top["tx_hash"] != "0x"+hash || top["tenant_id"] != nil || top["tenant_code"] != nil || top["ticket"] != nil {
		t.Errorf("transfer row = %v", top)
	}
	if recall["ticket"] != "BACK-"+n.code || recall["amount_usd"] != "-25" || recall["tenant_code"] != n.code || recall["settlement_id"] != nil {
		t.Errorf("clawback row = %v", recall)
	}
	if fee["settlement_id"] != done.String() || fee["amount_usd"] != "125" {
		t.Errorf("fee row = %v", fee)
	}
	scoped := "/platform-wallet/ledger?tenant_id=" + n.id.String()
	if r := v.want(200, v.super, "GET", scoped+"&limit=1&page=2", nil); len(r.list()) != 1 || r.list()[0].(obj)["type"] != "FEE" ||
		!strings.Contains(r.raw, `"total_items":2`) || !strings.Contains(r.raw, `"page_size":1`) {
		t.Errorf("second page = %s", r.raw)
	}
	if r := v.want(200, v.super, "GET", scoped+"&type=clawback", nil); len(r.list()) != 1 {
		t.Errorf("clawbacks = %s", r.raw)
	}
	v.want(400, v.super, "GET", "/platform-wallet/ledger?type=GIFT", nil)
	v.want(400, v.super, "GET", "/platform-wallet/ledger?limit=x", nil)

	list := v.want(200, v.super, "GET", "/platform-wallet/transfers?limit=2", nil).list()
	first, second := find(list, "id", right.String()), find(list, "id", wrong.String())
	if first == nil || second == nil || first["voided_at"] != nil || !strings.Contains(first["recorded_by"].(string), "@") ||
		second["voided_at"] == nil || second["void_reason"] != "typo" || second["to_address"] != "0xabc" {
		t.Errorf("transfers = %v", list)
	}
	if r := v.want(200, v.super, "GET", "/platform-wallet/transfers?limit=1&page=2", nil); len(r.list()) != 1 || r.list()[0].(obj)["id"] != wrong.String() {
		t.Errorf("second page = %s", r.raw)
	}
}

func TestPG_OnlySuperAdminSeesThePlatformFee(t *testing.T) {
	v := newEnv(t)
	n := v.tenant()
	scope := "?tenant_id=" + n.id.String()
	done, next := v.settlement(n, time.Now(), "OPEN", "1000"), v.settlement(n, time.Now().Add(time.Hour), "OPEN")
	paid := v.feeTrade(n, "GOLD", "1000", "125", done, nil, true)
	v.release(done)
	wallet := uuid.New()
	v.exec(`INSERT INTO wallet_accounts (id, tenant_id, tenant_user_id, available_balance) VALUES ($1, $2, $3, 875)`, wallet, n.id, n.member)
	v.exec(`INSERT INTO wallet_ledgers (tenant_id, wallet_account_id, type, amount, available_before, available_after, pending_before, pending_after, held_before, held_after, reference_type, reference_id)
		VALUES ($1, $2, 'COMMISSION_RELEASE', 875, 0, 875, 0, 0, 875, 0, 'SETTLEMENT', $3)`, n.id, wallet, done)
	v.feeTrade(n, "BACK", "-200", "-25", next, paid, false)
	v.feeTrade(n, "FREE", "500", "0", next, nil, true)

	operator, broker := v.admin("OPERATOR", true), v.admin("TENANT", false, n.id)
	for who, token := range map[string]string{"super admin": v.super, "operator": operator, "broker": broker} {
		super := token == v.super
		for _, path := range []string{"/platform-fees" + scope, "/platform-wallet", "/platform-wallet/ledger", "/platform-wallet/transfers"} {
			code := 403
			if super {
				code = 200
			}
			v.want(code, token, "GET", path, nil)
		}
		fee := func(what string, row obj, want string) {
			t.Helper()
			if got, ok := row["platform_fee_usd"]; ok != super {
				t.Errorf("%s: platform_fee_usd of %s present = %v", who, what, ok)
			} else if super {
				v.money(what, got, want)
			}
		}
		trades := v.want(200, token, "GET", "/trades"+scope, nil)
		fee("trade", find(trades.data, "ticket", "GOLD"), "125")
		fee("recall", find(trades.data, "ticket", "BACK"), "-25")
		fee("free trade", find(trades.data, "ticket", "FREE"), "0")
		gold := find(trades.data, "ticket", "GOLD")
		v.money("gross rebate", gold["rebate_usd"], "1000")
		v.money("members' part", gold["commission_usd"], "875")

		settlements := v.want(200, token, "GET", "/settlements"+scope, nil)
		released, open := find(settlements.data, "id", done.String()), find(settlements.data, "id", next.String())
		fee("released settlement", released, "125")
		fee("open settlement", open, "-25")
		for key, want := range map[string]string{"expected_usd": "1000", "release_usd": "875", "already_available_usd": "0", "recalled_released_usd": "0", "outstanding_usd": "0"} {
			v.money("released "+key, released[key], want)
		}
		for key, want := range map[string]string{"expected_usd": "300", "release_usd": "500", "already_available_usd": "0", "recalled_released_usd": "175", "outstanding_usd": "300"} {
			v.money("open "+key, open[key], want)
		}
		window := v.want(200, token, "GET", "/tenants/"+n.id.String(), nil).obj()["window"].(obj)
		for key, want := range map[string]string{"rebate_usd": "1500", "clawback_usd": "200", "commission_usd": "1200", "commission_recalled_usd": "175"} {
			v.money("window "+key, window[key], want)
		}
		if raw := trades.raw + settlements.raw; !super && strings.Contains(raw, "platform") {
			t.Errorf("the %s is told of a platform fee: %s", who, raw)
		}
	}
	// What the broker owes counts the fee
	v.money("receivable", v.want(200, v.super, "GET", "/receivables"+scope, nil).list()[0].(obj)["open_expected_usd"], "300")
}

func TestPG_PlatformFeeChecks(t *testing.T) {
	v := newEnv(t)
	n := v.tenant()
	open := v.settlement(n, time.Now(), "OPEN")
	good := v.feeTrade(n, "GOOD", "100", "10", open, nil, true)
	v.feeTrade(n, "ALL", "5", "5", nil, nil, true) // the fee takes everything, so nobody has a share
	v.feeTrade(n, "BACK", "-20", "-2", open, good, true)
	rollback := errors.New("rollback")
	// kinds runs the checks after one change that is never committed.
	kinds := func(change string, args ...any) string {
		t.Helper()
		var out []string
		err := database.WithinTransaction(context.Background(), v.pool, func(ctx context.Context) error {
			db := database.ResolveExecutor(ctx, v.pool, nil)
			// Other tests leave trades without shares
			if _, err := db.Exec(ctx, `UPDATE platform_wallet SET balance_usd = (SELECT COALESCE(SUM(amount_usd), 0) FROM platform_ledgers)`); err != nil {
				return err
			}
			if change != "" {
				if _, err := db.Exec(ctx, change, args...); err != nil {
					return err
				}
			}
			list, err := v.h.platformFeeNotices(ctx)
			if err != nil {
				return err
			}
			for _, x := range list {
				if x.TenantID == nil || *x.TenantID == n.id {
					out = append(out, x.Kind+" "+x.Level)
				}
			}
			return rollback
		})
		if !errors.Is(err, rollback) {
			t.Fatal(err)
		}
		return strings.Join(out, ", ")
	}
	const entry = `WITH w AS (UPDATE platform_wallet SET balance_usd = balance_usd + $1 RETURNING balance_usd)
		INSERT INTO platform_ledgers (type, amount_usd, balance_after, tenant_id, transaction_id) SELECT 'CLAWBACK', $1, balance_usd, $2, $3 FROM w`
	for name, tc := range map[string]struct {
		change string
		args   []any
		want   string
	}{
		"all in order":            {"", nil, ""},
		"balance without a row":   {`UPDATE platform_wallet SET balance_usd = balance_usd + 0.000001`, nil, "platform_wallet critical"},
		"negative after a recall": {entry, []any{"-1000000000", n.id, good}, "platform_wallet warn"},
		"fee changed":             {`UPDATE transactions SET platform_fee_usd = 9.999999 WHERE id = $1`, []any{good}, "split critical"},
		"share lost":              {`DELETE FROM commission_transactions WHERE transaction_id = $1 AND role = 'F2'`, []any{good}, "split critical"},
		"released is final":       {`UPDATE transactions SET platform_fee_usd = 0, settlement_id = $2 WHERE id = $1`, []any{good, v.settlement(n, time.Now().Add(time.Hour), "RELEASED")}, ""},
	} {
		if got := kinds(tc.change, tc.args...); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	if raw := v.want(200, v.super, "GET", "/notices", nil).raw; strings.Contains(raw, "platform_wallet") || strings.Contains(raw, "split") {
		t.Error("the fee checks reached the list of warnings")
	}
}
