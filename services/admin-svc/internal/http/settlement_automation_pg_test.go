//go:build pgintegration

package http

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
)

func (v *env) deposit(tenant any, remaining string, at time.Time) string {
	v.t.Helper()
	id := uuid.New()
	hash := "0x" + strings.Repeat(strings.ReplaceAll(id.String(), "-", ""), 2)
	v.exec(`INSERT INTO broker_deposits (id, chain_id, token, treasury, tx_hash, log_index, block_number, from_address, amount_usd, remaining_usd, received_at, tenant_id)
		VALUES ($1, 97, '0xt', '0xr', $2, 0, 1, '0xs', 10, $3, $4, $5)`, id, hash, remaining, at, tenant)
	return id.String()
}

func TestPG_SettlementAutomationView(t *testing.T) {
	v := newEnv(t)
	n, now := v.tenant(), time.Now()
	get := func() obj {
		t.Helper()
		return v.want(200, v.super, "GET", "/settlement-automation?tenant_id="+n.id.String(), nil).obj()
	}
	if r := get()["tenants"].([]any)[0].(obj); get()["treasury"] != nil || r["mode"] != "MANUAL" || r["blocked_date"] != nil || len(r["wallets"].([]any)) != 0 {
		t.Errorf("a broker without a rule = %v", get())
	}

	v.h.treasury = &contracts.DepositAccount{ChainID: 97, Token: "0xt", Treasury: uuid.NewString()}
	v.exec(`INSERT INTO settlement_rules (tenant_id, mode, blocked_date, updated_by) VALUES ($1, 'REALTIME', '2026-03-10', $2)`, n.id, v.someAdmin())
	v.exec(`INSERT INTO broker_wallets (tenant_id, address, label, created_by) VALUES ($1, $2, 'main', $3)`, n.id, uuid.NewString(), v.someAdmin())
	waiting, used, unknown := v.deposit(n.id, "4", now), v.deposit(n.id, "0", now.Add(-time.Hour)), v.deposit(nil, "10", now)
	r := get()["tenants"].([]any)[0].(obj)
	if r["mode"] != "REALTIME" || r["blocked_date"] != "2026-03-10" || r["wallets"].([]any)[0].(obj)["label"] != "main" {
		t.Errorf("rule = %v", r)
	}
	v.money("waiting", r["waiting_usd"], "4")
	if tr := get()["treasury"].(obj); tr["chain_id"] != 97.0 || tr["checked_at"] != nil {
		t.Errorf("treasury = %v", tr)
	}

	mine := v.want(200, v.super, "GET", "/deposits?tenant_id="+n.id.String(), nil).list()
	if len(mine) != 2 || mine[0].(obj)["id"] != waiting || mine[0].(obj)["status"] != "WAITING" || mine[1].(obj)["id"] != used || mine[1].(obj)["status"] != "USED" {
		t.Errorf("deposits = %v", mine)
	}
	status := func(want string) bool {
		return strings.Contains(v.want(200, v.super, "GET", "/deposits?page_size=500&status="+want, nil).raw, unknown)
	}
	if !status("unknown") || status("WAITING") {
		t.Error("the unknown deposit has the wrong status")
	}
	if strings.Contains(v.want(200, v.admin("OPERATOR", false, n.id), "GET", "/deposits?page_size=500", nil).raw, unknown) {
		t.Error("an operator of one broker sees money of an unknown sender")
	}
	v.want(400, v.super, "GET", "/deposits?status=LOST", nil)

	notices := func(token string) string {
		t.Helper()
		var keys []string
		for _, x := range v.want(200, token, "GET", "/notices", nil).list() {
			keys = append(keys, x.(obj)["key"].(string))
		}
		return strings.Join(keys, " ")
	}
	has := func(list string, keys ...string) {
		t.Helper()
		for _, k := range keys {
			if want := !strings.HasPrefix(k, "!"); strings.Contains(list, strings.TrimPrefix(k, "!")) != want {
				t.Errorf("%s in %q: want %v", k, list, want)
			}
		}
	}
	has(notices(v.super), "realtime:"+n.id.String(), "deposit:unknown", "deposit:silent")
	has(notices(v.admin("TENANT", false, n.id)), "realtime:"+n.id.String(), "!deposit:")
	a := v.h.treasury
	v.exec(`INSERT INTO deposit_cursors (chain_id, token, treasury, last_block) VALUES ($1, $2, $3, 5)`, a.ChainID, a.Token, a.Treasury)
	v.exec(`UPDATE broker_deposits SET ignored_at = NOW() WHERE tenant_id IS NULL`)
	v.exec(`UPDATE settlement_rules SET mode = 'MANUAL' WHERE tenant_id = $1`, n.id)
	has(notices(v.super), "!realtime:"+n.id.String(), "!deposit:")
}

func TestPG_StatementMismatches(t *testing.T) {
	v := newEnv(t)
	n, _ := v.moneyBook()
	v.at("2026-03-12 12:00")
	days := func(list ...string) string {
		t.Helper()
		out, err := v.h.StatementMismatches(context.Background(), n.id, list)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(out, ",")
	}
	// Only the 10th has a statement, so only it can differ
	if got := days("2026-03-09", "2026-03-10", "2026-03-11"); got != "2026-03-10" {
		t.Errorf("differing days = %q", got)
	}
	v.statement(n, "2026-03-11", "PROCESSED", [3]string{"TRADE", "MISSING", "1"})
	if got := days("2026-03-11", "2026-03-10"); got != "2026-03-10,2026-03-11" {
		t.Errorf("differing days = %q", got)
	}
	v.exec(`UPDATE broker_statements SET received_at = '2026-03-11 23:59+00' WHERE tenant_id = $1 AND statement_date = '2026-03-11'`, n.id)
	if got := days("2026-03-10", "2026-03-11"); got != "2026-03-10" {
		t.Errorf("a statement from before the day ended was trusted: %q", got)
	}
	v.exec(`UPDATE broker_statements SET status = 'FAILED' WHERE tenant_id = $1`, n.id)
	if got := days("2026-03-10", "2026-03-11"); got != "" {
		t.Errorf("a failed statement says nothing, got %q", got)
	}
}
