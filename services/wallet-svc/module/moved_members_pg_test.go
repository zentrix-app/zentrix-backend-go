//go:build pgintegration

package module

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// What a branch did under its former F0 stays between them: neither the figures of the people nor sums may tell the next F0.
func TestPG_NextF0LearnsNothingOfTheFormerOnes(t *testing.T) {
	p := newPgEnv(t)
	a0, a1, a2 := p.branch()
	b0, _, _ := a0.second()
	a2.trade("old", "7", hoursAgo(8))
	a1.trade("old-own", "5", hoursAgo(8))
	a1.becomes("F1", b0, hoursAgo(5))
	p.agree(b0, a1, "20", "40", hoursAgo(5))
	a2.trade("new", "2", hoursAgo(2))

	_, nodes := b0.tree()
	f1, f2 := nodes[a1.id], nodes[a2.id]
	equal(t, "2 1000 120", f1.TotalLots.String()+" "+f1.BranchRebate.String()+" "+f1.TotalCommission.String())
	equal(t, "2 80", f2.TotalLots.String()+" "+f2.TotalCommission.String())

	// The former F0 as a client of the next one: his old income is his own business.
	p.report(a0.tenant, a0.id.String(), "F2", b0.id.String(), hoursAgo(1))
	p.sync(a0.tenant)
	equal(t, "F2 under "+b0.id.String(), a0.place())
	raw := b0.read("/tree/"+b0.path(), nil)
	i := strings.Index(raw, a0.id.String())
	if i < 0 {
		t.Fatal("the former F0 is not listed", raw)
	}
	if strings.Contains(raw, `"total_commission":"600"`) || strings.Contains(raw, `"total_commission":"300"`) {
		t.Fatal("shows what he earned as an F0", raw)
	}
}

// Somebody who rises keeps the view he had of his old trades: his own share and nothing of his uplines.
func TestPG_RisingShowsNoUplineOfOldTrades(t *testing.T) {
	for _, tier := range []string{"F0", "F1"} {
		p := newPgEnv(t)
		a0, a1, _ := p.branch()
		b0, _, _ := a0.second()
		x := a0.outsider()
		x.becomes("F2", a1, hoursAgo(20))
		x.trade("shared", "1", hoursAgo(8))
		p.exec(`UPDATE commission_agreements SET rate = 0 WHERE tenant_id = $1 AND parent_tenant_user_id = $2 AND child_tenant_user_id IS NULL`, a0.tenant, a1.id)
		x.trade("nothing", "1", hoursAgo(7))
		upline := b0
		if tier == "F0" {
			upline = nil
		}
		x.becomes(tier, upline, hoursAgo(5))

		for _, ticket := range []string{"shared", "nothing"} {
			code, body := p.do(x.token(), http.MethodGet, "/trades/"+ticket, "")
			equal(t, http.StatusOK, code, body)
			for _, secret := range []string{`"split":{`, a0.id.String(), a1.id.String(), `"1000"`, `"700"`, `"420"`} {
				if strings.Contains(body, secret) {
					t.Fatal(tier, ticket, "tells", secret, body)
				}
			}
		}
		raw := x.read("/earnings/summary?days=0", nil)
		if strings.Contains(raw, "1000") || strings.Contains(raw, "420") || !strings.Contains(raw, `"280"`) {
			t.Fatal(tier, "sums what his uplines got", raw)
		}
	}
}

// The broker says late that a direct trader of one F0 had already joined an agent of another one.
func TestPG_LateMoveShowsNoTradeOfAnotherF0(t *testing.T) {
	p := newPgEnv(t)
	a0, _, _ := p.branch()
	b0, b1, _ := a0.second()
	x := a0.outsider()
	x.becomes("F2", a0, hoursAgo(20))
	x.trade("his", "3", hoursAgo(3))
	p.requireShares(a0.tenant, "his", map[*pgMember]string{a0: "1000"})
	x.becomes("F2", b1, hoursAgo(4))

	if _, shown := b1.listed(20)["his"]; shown {
		t.Fatal("listed")
	}
	code, body := p.do(b1.token(), http.MethodGet, "/trades/his", "")
	equal(t, http.StatusForbidden, code, body)
	_, overview := b1.overview()
	contains(t, overview, `"totalVolume":"0"`)
	_, nodes := b0.tree()
	equal(t, "0", nodes[b1.id].TotalLots.String())
	_, nodes = b1.tree()
	equal(t, "0", nodes[x.id].TotalLots.String())
}

// An F1 is the upline of a trader from when he became an F1, not from when he last changed his F0.
func TestPG_TraderReportedAfterHisAgentMoved(t *testing.T) {
	p := newPgEnv(t)
	a0, a1, _ := p.branch()
	b0, _, _ := a0.second()
	x := a0.outsider()
	x.trade("early", "1", hoursAgo(8))
	a1.becomes("F1", b0, hoursAgo(5))
	x.becomes("F2", a1, hoursAgo(20))
	p.splitWaiting()
	p.requireShares(a0.tenant, "early", map[*pgMember]string{a0: "300", a1: "420", x: "280"})
	p.requireTree(a0.tenant)
}

func TestPG_WaitingTradeOfSomebodyWhoLeftIsSplit(t *testing.T) {
	p := newPgEnv(t)
	a0, a1, _ := p.branch()
	p.report(a0.tenant, "gone", "F2", a1.id.String(), hoursAgo(20))
	p.sync(a0.tenant)
	gone := p.clientMember(a0.tenant, "gone")
	p.report(a0.tenant, "gone", "F2", "", hoursAgo(4))
	p.sync(a0.tenant)
	account := p.account(a0.tenant, nil)
	p.mustDeliver(a0.tenant, account, "early", hoursAgo(8))
	p.mustDeliver(a0.tenant, account, "late", hoursAgo(2))
	p.exec(`UPDATE trading_accounts SET tenant_user_id = $2, external_client_id = 'gone' WHERE id = $1`, account, gone.id)
	p.splitWaiting()
	p.requireShares(a0.tenant, "early", map[*pgMember]string{a0: "300", a1: "420", gone: "280"})
	p.requireWaiting(a0.tenant, "late")
}

// A server that stops between the split of a waiting trade and its recall leaves the recall to the next run.
func TestPG_RecallMissedAfterTheSplitIsApplied(t *testing.T) {
	p := newPgEnv(t)
	f0, a, _ := p.branch()
	x := f0.outsider()
	x.trade("w", "1", hoursAgo(3))
	raw := fmt.Sprintf(`{"schema_version":1,"type":"CLAWBACK","tenant_id":%q,"clawback":{"clawback_id":"cb-w","original_ticket":"w","account_number":%q,"amount":"500","currency":"USD"}}`, f0.tenant, p.accountOf(f0.tenant, "w"))
	if err := p.tradeWorker().Handle(context.Background(), "k", []byte(raw)); err != nil {
		t.Fatal(err)
	}
	x.becomes("F2", a, hoursAgo(1))
	var id uuid.UUID
	p.scan(&id, `SELECT id FROM transactions WHERE tenant_id = $1 AND external_transaction_id = 'w'`, f0.tenant)
	if _, err := p.affiliate().SplitWaiting(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	p.requireShares(f0.tenant, "w", map[*pgMember]string{f0: "300", a: "420", x: "280"})
	p.splitWaiting()
	p.requireShares(f0.tenant, "cb-w", map[*pgMember]string{f0: "-150", a: "-210", x: "-140"})
	p.splitWaiting()
	equal(t, "150 210 140", f0.held()+" "+a.held()+" "+x.held())
}

func TestPG_F0StepsDownAfterHisLastAgentBecameATrader(t *testing.T) {
	p := newPgEnv(t)
	b0, _, _ := p.branch()
	a0, a1, a2 := b0.second()
	a0.reported("F1", b0, hoursAgo(8))
	a1.reported("F2", b0, hoursAgo(5))
	a2.reported("F2", b0, hoursAgo(5))
	p.sync(a0.tenant)
	equal(t, "F1 under "+b0.id.String()+" ", a0.place()+" "+p.problem(a0.tenant, a0.id.String()))
	a0.trade("own", "1", hoursAgo(6))
	p.requireShares(a0.tenant, "own", map[*pgMember]string{a0: "1000"})
	p.requireTree(a0.tenant)
}

// A report without an event, such as one a migration put back, is applied by the periodic run.
func TestPG_ReportWithoutAnEventIsApplied(t *testing.T) {
	p := newPgEnv(t)
	tenant := p.tenant()
	p.report(tenant, "minh", "F0", "", hoursAgo(10))
	p.splitWaiting()
	equal(t, "F0", p.clientMember(tenant, "minh").place())
}
