//go:build pgintegration

package module

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

func (p *pgEnv) affiliate() service.AffiliateService {
	return service.NewAffiliateService(repository.NewTransactionManager(p.db), repository.NewTenantUserRepository(p.db), repository.NewAgreementRepository(p.db),
		repository.NewTransactionRepository(p.db), repository.NewCommissionRepository(p.db), repository.NewWalletRepository(p.db),
		repository.NewTradingAccountRepository(p.db), repository.NewPlatformRepository(p.db), p.tree(), service.WithAffiliateNotifier(service.NewNotifier(database.NewOutboxRepository(p.db))))
}

func (p *pgEnv) splitWaiting() {
	p.t.Helper()
	affiliate := p.affiliate()
	failures := service.NewIngestFailureService(repository.NewTransactionManager(p.db), repository.NewIngestFailureRepository(p.db), affiliate, nil)
	if err := service.NewWaitingTradeService(p.tree(), repository.NewTransactionRepository(p.db), affiliate, failures).RunOnce(context.Background()); err != nil {
		p.t.Fatal(err)
	}
}

// requireWaiting proves that a trade is stored and paid nobody.
func (p *pgEnv) requireWaiting(tenant uuid.UUID, ticket string) {
	p.t.Helper()
	equal(p.t, "PENDING", p.text(`SELECT status FROM transactions WHERE tenant_id = $1 AND external_transaction_id = $2`, tenant, ticket), ticket)
	p.requireShares(tenant, ticket, nil)
}

// second is another F0 of the same broker with an F1 at 50% and an F2 at 10%.
func (m *pgMember) second() (f0, f1, f2 *pgMember) {
	m.p.t.Helper()
	f0 = m.outsider()
	f0.becomes("F0", nil, hoursAgo(40))
	f1, f2 = m.outsider(), m.outsider()
	f1.reported("F1", f0, hoursAgo(40))
	f2.becomes("F2", f1, hoursAgo(40))
	m.p.agree(f0, f1, "50", "10", hoursAgo(40))
	return f0, f1, f2
}

func TestPG_TwoF0sOfOneBrokerNeverShareMoneyOrViews(t *testing.T) {
	p := newPgEnv(t)
	a0, a1, a2 := p.branch()
	b0, b1, b2 := a0.second()
	equal(t, "F0, F0", a0.place()+", "+b0.place())
	a2.trade("a", "1", hoursAgo(2))
	b2.trade("b", "2", hoursAgo(2))
	p.requireShares(a0.tenant, "a", map[*pgMember]string{a0: "300", a1: "420", a2: "280"})
	p.requireShares(a0.tenant, "b", map[*pgMember]string{b0: "500", b1: "450", b2: "50"})
	code, body := b2.clawback("cb", "b", "200", "USD")
	equal(t, http.StatusOK, code, body)
	equal(t, "400 360 40", b0.held()+" "+b1.held()+" "+b2.held())
	equal(t, "300", a0.held())

	for _, c := range []struct {
		viewer         *pgMember
		sees, hides    string
		agent, foreign *pgMember
	}{{a0, "a", "b", a1, b1}, {b0, "b", "a", b1, a1}} {
		listed := c.viewer.listed(20)
		if _, ok := listed[c.sees]; !ok {
			t.Fatal(c.sees, "missing in", listed)
		}
		if _, ok := listed[c.hides]; ok {
			t.Fatal("shows the other F0's trade", listed)
		}
		code, body = p.do(c.viewer.token(), http.MethodGet, "/trades/"+c.hides, "")
		equal(t, http.StatusForbidden, code, body)
		_, nodes := c.viewer.tree()
		if nodes[c.agent.id].ID == uuid.Nil || nodes[c.foreign.id].ID != uuid.Nil {
			t.Fatal("wrong tree", nodes)
		}
		code, body = p.do(c.viewer.token(), http.MethodPost, "/agreements/r1", fmt.Sprintf(
			`{"tenant_id":%q,"f0_tenant_user_id":%q,"f1_tenant_user_id":%q,"rate":"60"}`, a0.tenant, c.viewer.id, c.foreign.id))
		if code == http.StatusOK {
			t.Fatal("set the rate of another F0's F1", body)
		}
		o, _ := c.viewer.overview()
		equal(t, 1, len(o.TopAgents))
		equal(t, c.agent.id.String(), o.TopAgents[0].ID)
	}
	p.requireSplitsAddUp(a0.tenant)
	p.requireTree(a0.tenant)
}

func TestPG_AgentMovesToAnotherF0WithHisTraders(t *testing.T) {
	p := newPgEnv(t)
	a0, a1, a2 := p.branch() // 70 / 40
	b0, _, _ := a0.second()
	a1.becomes("F1", b0, hoursAgo(5))
	equal(t, "F1 under "+b0.id.String()+", F2 under "+a1.id.String(), a1.place()+", "+a2.place())
	p.requireTree(a0.tenant)

	a2.trade("before", "1", hoursAgo(6))
	a2.trade("no-deal", "1", hoursAgo(4))
	p.agree(b0, a1, "20", "40", hoursAgo(3))
	a2.trade("new-deal", "1", hoursAgo(2))
	p.requireShares(a0.tenant, "before", map[*pgMember]string{a0: "300", a1: "420", a2: "280"})
	p.requireShares(a0.tenant, "no-deal", map[*pgMember]string{b0: "1000"})
	p.requireShares(a0.tenant, "new-deal", map[*pgMember]string{b0: "800", a1: "120", a2: "80"})
	equal(t, 1, p.notices(a1, "BRANCH_MOVED"))
	equal(t, 1, p.notices(a2, "RATE_CHANGED"))
	equal(t, "before", tickets(a0.shares("")))
	p.requireSplitsAddUp(a0.tenant)
}

func TestPG_AgentBecomesAnF0WithHisTraders(t *testing.T) {
	p := newPgEnv(t)
	a0, a1, a2 := p.branch()
	a1.becomes("F0", nil, hoursAgo(5))
	equal(t, "F0, F0, F2 under "+a1.id.String(), a0.place()+", "+a1.place()+", "+a2.place())
	a2.trade("before", "1", hoursAgo(6))
	a2.trade("after", "1", hoursAgo(4))
	p.requireShares(a0.tenant, "before", map[*pgMember]string{a0: "300", a1: "420", a2: "280"})
	p.requireShares(a0.tenant, "after", map[*pgMember]string{a1: "1000"})
	equal(t, 0, p.count(`SELECT COUNT(*) FROM commission_agreements WHERE tenant_id = $1 AND effective_to IS NULL`, a0.tenant))
	p.requireTree(a0.tenant)

	// And back: the traders are his again, without a new word about them.
	a1.becomes("F1", a0, hoursAgo(2))
	equal(t, "F1 under "+a0.id.String()+", F2 under "+a1.id.String(), a1.place()+", "+a2.place())
	p.requireTree(a0.tenant)
}

func TestPG_F0StepsDownOnlyWithoutAgents(t *testing.T) {
	p := newPgEnv(t)
	a0, a1, a2 := p.branch()
	b0, _, _ := a0.second()
	a0.reported("F1", b0, hoursAgo(8))
	p.sync(a0.tenant)
	equal(t, "F0 has_agents", a0.place()+" "+p.problem(a0.tenant, a0.id.String()))
	a2.trade("still-his", "1", hoursAgo(7))
	p.requireShares(a0.tenant, "still-his", map[*pgMember]string{a0: "300", a1: "420", a2: "280"})

	a1.becomes("F1", b0, hoursAgo(5)) // the last one leaves later than the F0 was said to step down
	equal(t, "F1 under "+b0.id.String()+" ", a0.place()+" "+p.problem(a0.tenant, a0.id.String()))
	a2.trade("between", "1", hoursAgo(6))
	p.requireShares(a0.tenant, "between", map[*pgMember]string{a0: "300", a1: "420", a2: "280"})
	p.requireTree(a0.tenant)
}

// Two F0s who should stand under each other: neither may lose his place on such a report.
func TestPG_CircularReportsChangeNothing(t *testing.T) {
	p := newPgEnv(t)
	a0, _, _ := p.branch()
	x, y := a0.outsider(), a0.outsider()
	x.reported("F1", y, hoursAgo(5))
	y.reported("F1", x, hoursAgo(5))
	p.sync(a0.tenant)
	equal(t, "F2, F2", x.place()+", "+y.place())
	b0, b1, _ := a0.second()
	b0.reported("F1", b1, hoursAgo(5))
	b1.reported("F1", b0, hoursAgo(5))
	p.sync(a0.tenant)
	equal(t, "F0, F1 under "+b0.id.String(), b0.place()+", "+b1.place())
	p.requireTree(a0.tenant)
}

func TestPG_TradeWaitsForAPlace(t *testing.T) {
	p := newPgEnv(t)
	tenant := p.tenant()
	account := p.clientAccount(tenant, "hung")
	p.mustDeliver(tenant, account, "waiting", hoursAgo(4))
	p.mustDeliver(tenant, account, "waiting", hoursAgo(4)) // delivered twice
	p.requireWaiting(tenant, "waiting")

	// An F0 alone decides nothing: the broker has not said that Hung is his.
	p.report(tenant, "minh", "F0", "", hoursAgo(10))
	p.report(tenant, "lan", "F1", "minh", hoursAgo(10))
	p.sync(tenant)
	minh, lan := p.clientMember(tenant, "minh"), p.clientMember(tenant, "lan")
	p.agree(minh, lan, "70", "40", hoursAgo(10))
	p.splitWaiting()
	p.requireWaiting(tenant, "waiting")
	equal(t, 0, len(minh.listed(20)))

	p.report(tenant, "hung", "F2", "lan", hoursAgo(1))
	p.sync(tenant)
	hung := p.clientMember(tenant, "hung")
	codes := parallel(func() int { p.splitWaiting(); return 0 }, func() int { p.splitWaiting(); return 0 })
	equal(t, 2, tally(codes, 0))
	p.requireShares(tenant, "waiting", map[*pgMember]string{minh: "300", lan: "420", hung: "280"})
	equal(t, "300 420 280", minh.held()+" "+lan.held()+" "+hung.held())
	equal(t, "PROCESSED", p.text(`SELECT status FROM transactions WHERE tenant_id = $1`, tenant))
	equal(t, 1, p.count(`SELECT COUNT(*) FROM transactions WHERE tenant_id = $1 AND tenant_user_id = $2`, tenant, hung.id))
	p.requireSplitsAddUp(tenant)
}

func TestPG_WaitingTradeIsShownToItsTraderAndKeepsItsRecall(t *testing.T) {
	p := newPgEnv(t)
	f0, a, _ := p.branch()
	x := f0.outsider()
	x.trade("w", "1", hoursAgo(3))
	p.requireWaiting(f0.tenant, "w")
	equal(t, "waiting", *x.shares("")["w"].Mine.ZeroReason)
	if _, shown := f0.listed(20)["w"]; shown {
		t.Fatal("nobody's client is shown to an F0")
	}
	code, body := p.do(f0.token(), http.MethodGet, "/trades/w", "")
	equal(t, http.StatusForbidden, code, body)

	raw := fmt.Sprintf(`{"schema_version":1,"type":"CLAWBACK","tenant_id":%q,"clawback":{"clawback_id":"cb-w","original_ticket":"w","account_number":%q,"amount":"500","currency":"USD"}}`, f0.tenant, p.accountOf(f0.tenant, "w"))
	if err := p.tradeWorker().Handle(context.Background(), "k", []byte(raw)); err != nil {
		t.Fatal(err)
	}
	equal(t, 1, p.count(`SELECT COUNT(*) FROM ingest_failures WHERE tenant_id = $1 AND status = 'OPEN'`, f0.tenant))
	x.becomes("F2", a, hoursAgo(1))
	p.splitWaiting()
	p.requireShares(f0.tenant, "w", map[*pgMember]string{f0: "300", a: "420", x: "280"})
	p.requireShares(f0.tenant, "cb-w", map[*pgMember]string{f0: "-150", a: "-210", x: "-140"})
	equal(t, 0, p.count(`SELECT COUNT(*) FROM ingest_failures WHERE tenant_id = $1 AND status = 'OPEN'`, f0.tenant))
	p.requireSplitsAddUp(f0.tenant)
}

func TestPG_DirectTraderPaysHisOwnF0(t *testing.T) {
	p := newPgEnv(t)
	a0, _, _ := p.branch()
	b0, _, _ := a0.second()
	x := a0.outsider()
	x.becomes("F2", b0, hoursAgo(5))
	x.trade("t", "1", hoursAgo(1))
	p.requireShares(a0.tenant, "t", map[*pgMember]string{b0: "1000"})
	for viewer, want := range map[*pgMember]int{a0: 0, b0: 1} {
		code, body := p.do(viewer.token(), http.MethodGet, "/tree/"+viewer.path(), "")
		equal(t, http.StatusOK, code, body)
		var res struct {
			Data struct {
				Downlines, Unlinked []struct{ ID string }
			}
		}
		if err := json.Unmarshal([]byte(body), &res); err != nil {
			t.Fatal(err, body)
		}
		equal(t, want, len(res.Data.Unlinked))
		for _, n := range res.Data.Downlines {
			if n.ID == x.id.String() {
				t.Fatal("listed twice", body)
			}
		}
	}
	p.requireTree(a0.tenant)
}

func TestPG_SettlementTakesOnlySplitTrades(t *testing.T) {
	p := newPgEnv(t)
	f0, a, f2 := p.branch()
	x := f0.outsider()
	f2.trade("paid", "1", hoursAgo(3))
	x.trade("w", "1", hoursAgo(3))
	take := func() string {
		var sum string
		id := uuid.New()
		p.exec(`INSERT INTO broker_settlements (id, tenant_id, cutoff, carried_usd, note, created_by) SELECT $1, $2, NOW(), 0, '', id FROM admins LIMIT 1`, id, f0.tenant)
		d, err := repository.NewSettlementRepository(p.db).TakeTransactions(context.Background(), f0.tenant, id, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		sum = d.String()
		return sum
	}
	equal(t, "1000", take(), "the waiting trade is no debt yet")
	x.becomes("F2", a, hoursAgo(1))
	p.splitWaiting()
	equal(t, "1000", take())
}
