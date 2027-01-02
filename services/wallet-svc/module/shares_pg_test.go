//go:build pgintegration

package module

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type shareView struct {
	ViewerRole string
	Mine       struct {
		Amount, Recalled, Net decimal.Decimal
		State                 string
		ZeroReason            *string
		ReleasedAt            *time.Time
	}
	Split *struct {
		Total, Branch, Agent, Trader decimal.Decimal
		R1, R2, Master               *decimal.Decimal
	}
	PerLot *decimal.Decimal
	Ticket string
	Type   string
	Lots   decimal.Decimal
}

// String is "role amount-recalled=net state reason".
func (v shareView) String() string {
	reason := ""
	if v.Mine.ZeroReason != nil {
		reason = " " + *v.Mine.ZeroReason
	}
	return fmt.Sprintf("%s %s-%s=%s %s%s", v.ViewerRole, v.Mine.Amount, v.Mine.Recalled, v.Mine.Net, v.Mine.State, reason)
}

type flowView struct {
	Kind                               string
	Trades                             int
	Lots, Total, Branch, Agent, Trader decimal.Decimal
	Master                             *decimal.Decimal
	Mine                               decimal.Decimal
}

func (f flowView) String() string {
	master := "hidden"
	if f.Master != nil {
		master = f.Master.String()
	}
	return fmt.Sprintf("%s %d trades %s lots, %s = %s + %s (%s + %s), mine %s", f.Kind, f.Trades, f.Lots, f.Total, master, f.Branch, f.Agent, f.Trader, f.Mine)
}

type earningsView struct {
	Role   string
	Mine   struct{ Earned, Recalled, Net, Held, Released decimal.Decimal }
	Trades int
	Lots   decimal.Decimal
	PerLot *decimal.Decimal
	Sum    *flowView
	Groups []flowView
}

func (e earningsView) groups() string {
	out := make([]string, len(e.Groups))
	for i, g := range e.Groups {
		out[i] = g.String()
	}
	return strings.Join(out, "; ")
}

type nodeView struct {
	ID              uuid.UUID
	Role            string
	Flow            *flowView
	TotalLots       decimal.Decimal  `json:"total_lots"`
	TotalCommission decimal.Decimal  `json:"total_commission"`
	BranchRebate    *decimal.Decimal `json:"branch_rebate"`
	Viewer          *decimal.Decimal `json:"viewer_commission"`
	Received        *string          `json:"received_rate"`
	Given           *string          `json:"rebate_rate"`
}

// read decodes the data of a successful GET.
func (m *pgMember) read(path string, data any) (raw string) {
	m.p.t.Helper()
	code, raw := m.p.do(m.token(), http.MethodGet, path, "")
	equal(m.p.t, http.StatusOK, code, path, raw)
	res := struct{ Data any }{data}
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		m.p.t.Fatal(err, raw)
	}
	return raw
}

func (m *pgMember) shares(query string) map[string]shareView {
	m.p.t.Helper()
	var items []shareView
	raw := m.read("/trades?page_size=100"+query, &items)
	contains(m.p.t, raw, fmt.Sprintf(`"total_items":%d`, len(items)))
	out := map[string]shareView{}
	for _, item := range items {
		out[item.Ticket] = item
	}
	return out
}

func tickets(items map[string]shareView) string {
	names := []string{}
	for ticket := range items {
		names = append(names, ticket)
	}
	slices.Sort(names)
	return strings.Join(names, " ")
}

func (m *pgMember) earnings(days string) (e earningsView) {
	m.p.t.Helper()
	m.read("/earnings/summary?days="+days, &e)
	return e
}

func (m *pgMember) tree() (viewer nodeView, nodes map[uuid.UUID]nodeView) {
	m.p.t.Helper()
	var res struct {
		Viewer    nodeView
		Downlines []nodeView
	}
	m.read("/tree/"+m.path(), &res)
	nodes = map[uuid.UUID]nodeView{}
	for _, n := range res.Downlines {
		nodes[n.ID] = n
	}
	return res.Viewer, nodes
}

func same(t *testing.T, want, got decimal.Decimal, msg ...any) {
	t.Helper()
	if !want.Equal(got) {
		t.Fatalf("got %s, want %s %v", got, want, msg)
	}
}

func (f flowView) requireParts(t *testing.T, msg ...any) {
	t.Helper()
	same(t, f.Branch, f.Agent.Add(f.Trader), msg...)
	if f.Master != nil {
		same(t, f.Total, f.Master.Add(f.Branch), msg...)
		same(t, f.Mine, *f.Master, msg...)
	}
}

// requireSharesAddUp reads everything everyone may see. members must hold all who were ever paid in the tenant.
func (p *pgEnv) requireSharesAddUp(members ...*pgMember) {
	t := p.t
	t.Helper()
	amounts, nets := map[string]decimal.Decimal{}, map[string]decimal.Decimal{}
	for _, m := range members {
		var net, lots decimal.Decimal
		trades := 0
		for ticket, item := range m.shares("") {
			var detail shareView
			raw := m.read("/trades/"+ticket, &detail)
			if item.Type == "CLAWBACK" {
				equal(t, p.text(`SELECT o.external_transaction_id FROM transactions c JOIN transactions o ON o.id = c.original_transaction_id
					WHERE c.tenant_id = $1 AND c.external_transaction_id = $2`, m.tenant, ticket), detail.Ticket, "a clawback opens its trade")
			} else {
				equal(t, item.String()+fmt.Sprint(item.PerLot), detail.String()+fmt.Sprint(detail.PerLot), "list and detail of", ticket, raw)
				if item.Mine.State != "none" {
					net, lots, trades = net.Add(item.Mine.Net), lots.Add(item.Lots), trades+1
				}
			}
			same(t, item.Mine.Net, item.Mine.Amount.Sub(item.Mine.Recalled), ticket)
			equal(t, item.Mine.State == "none", item.Mine.ZeroReason != nil, ticket)
			amounts[ticket], nets[ticket] = amounts[ticket].Add(item.Mine.Amount), nets[ticket].Add(item.Mine.Net)

			equal(t, item.ViewerRole == "F2", item.Split == nil, ticket)
			equal(t, item.ViewerRole == "F2" && item.Lots.IsPositive(), item.PerLot != nil, ticket)
			if s := item.Split; s != nil {
				same(t, s.Branch, s.Agent.Add(s.Trader), ticket)
				equal(t, item.ViewerRole == "F0", s.Master != nil, ticket)
				part := s.Agent
				if s.Master != nil {
					same(t, s.Total, s.Branch.Add(*s.Master), ticket)
					part = *s.Master
				}
				if item.Mine.State != "none" {
					same(t, part, item.Mine.Amount, ticket)
				}
			}
		}

		e := m.earnings("0")
		same(t, net, e.Mine.Net, "earnings of", e.Role)
		same(t, e.Mine.Net, e.Mine.Earned.Sub(e.Mine.Recalled))
		same(t, e.Mine.Net, e.Mine.Held.Add(e.Mine.Released))
		equal(t, trades, e.Trades)
		same(t, lots, e.Lots)
		same(t, decimal.RequireFromString(m.held()), e.Mine.Held, "wallet of", e.Role)
		if e.Role == "F2" {
			equal(t, true, e.Sum == nil && e.Groups == nil)
			continue
		}
		var sum flowView
		for _, g := range e.Groups {
			g.requireParts(t, g)
			sum.Trades, sum.Lots, sum.Total = sum.Trades+g.Trades, sum.Lots.Add(g.Lots), sum.Total.Add(g.Total)
			sum.Branch, sum.Agent, sum.Trader, sum.Mine = sum.Branch.Add(g.Branch), sum.Agent.Add(g.Agent), sum.Trader.Add(g.Trader), sum.Mine.Add(g.Mine)
		}
		sum.Master = e.Sum.Master
		equal(t, sum.String(), e.Sum.String())
		e.Sum.requireParts(t)
		same(t, e.Mine.Net, e.Sum.Mine)

		_, nodes := m.tree()
		for _, n := range nodes {
			equal(t, e.Role == "F0", n.Flow.Master != nil)
			n.Flow.requireParts(t, n)
		}
		var o struct {
			Split struct {
				Total, OwnAmount decimal.Decimal
				You              struct{ Amount decimal.Decimal }
				F1, F2, Traders  struct{ Amount decimal.Decimal }
			}
			TopTraders []struct{ KeepAmount decimal.Decimal }
		}
		m.read("/analytics/overview", &o)
		same(t, o.Split.Total, o.Split.You.Amount.Add(o.Split.F1.Amount).Add(o.Split.F2.Amount).Add(o.Split.Traders.Amount), "overview")
		same(t, e.Mine.Net, o.Split.You.Amount.Add(o.Split.OwnAmount), "overview against earnings")
		if e.Role == "F1" {
			var kept decimal.Decimal
			for _, trader := range o.TopTraders {
				kept = kept.Add(trader.KeepAmount)
			}
			same(t, o.Split.You.Amount, kept, "rows of the traders")
		}
	}
	checked := 0
	for ticket, amount := range amounts {
		same(t, decimal.RequireFromString(p.text(`SELECT (rebate_usd - platform_fee_usd)::text FROM transactions WHERE tenant_id = $1 AND external_transaction_id = $2`, members[0].tenant, ticket)), amount, "shares of", ticket)
		same(t, decimal.RequireFromString(p.text(`SELECT SUM(x.rebate_usd - x.platform_fee_usd)::text FROM transactions t JOIN transactions x ON x.id = t.id OR x.original_transaction_id = t.id
			WHERE t.tenant_id = $1 AND t.external_transaction_id = $2`, members[0].tenant, ticket)), nets[ticket], "net shares of", ticket)
		checked++
	}
	equal(t, p.count(`SELECT COUNT(*) FROM transactions WHERE tenant_id = $1 AND (type = 'TRADE' OR rebate_usd <> platform_fee_usd)`, members[0].tenant), checked, "every transaction is somebody's")
}

func (p *pgEnv) requireShare(m *pgMember, ticket, want string) {
	p.t.Helper()
	item, ok := m.shares("")[ticket]
	if !ok {
		p.t.Fatal(ticket, "is not listed")
	}
	equal(p.t, want, item.String(), ticket)
}

func TestPG_SharesFollowThoseWhoWerePaid(t *testing.T) {
	p := newPgEnv(t)
	old, a, f2 := p.branch() // 70 / 40
	p.exec(`UPDATE tenant_users SET tree_path = id::text WHERE id = $1`, old.id)
	linked := time.Now().UTC().Add(-48 * time.Hour)
	b := old.child("F1", linked)
	p.agree(old, b, "50", "10", linked)
	next := old.outsider()
	next.becomes("F2", old, linked)
	ingest := func(m *pgMember, ticket string) { t.Helper(); m.trade(ticket, "2", time.Now()) }
	// The tree changes by whole seconds.
	wait := func() { time.Sleep(2100 * time.Millisecond) }

	f2.trade("first-stay", "2", yesterday())
	a.trade("a-own", "2", yesterday())
	next.trade("loose", "2", yesterday())
	f2.becomes("F2", b, time.Now())
	wait()
	ingest(f2, "under-b")

	// The branch is gone, what it paid is not.
	equal(t, "a-own first-stay", tickets(a.shares("")))
	p.requireShare(a, "first-stay", "F1 420-0=420 held")
	equal(t, "under-b", tickets(b.shares("")))
	equal(t, "first-stay under-b", tickets(f2.shares("")))
	code, body := p.do(b.token(), http.MethodGet, "/trades/first-stay", "")
	equal(t, http.StatusForbidden, code, body)
	code, body = p.do(a.token(), http.MethodGet, "/trades/under-b", "")
	equal(t, http.StatusForbidden, code, body)
	equal(t, "a-own first-stay", tickets(old.shares("&agentId="+a.id.String())))
	equal(t, "under-b", tickets(old.shares("&agentId="+b.id.String())))
	equal(t, "first-stay", tickets(a.shares("&agentId="+a.id.String()+"&traderId="+f2.id.String())), "filters narrow the scope")
	equal(t, "", tickets(a.shares("&agentId="+b.id.String())))
	_, nodes := old.tree()
	equal(t, " 2 trades 4 lots, 2000 = 600 + 1400 (1120 + 280), mine 600", nodes[a.id].Flow.String())
	equal(t, "4 lots, branch 2000, agent 1120, viewer 600", fmt.Sprintf("%s lots, branch %s, agent %s, viewer %s",
		nodes[a.id].TotalLots, nodes[a.id].BranchRebate, nodes[a.id].TotalCommission, nodes[a.id].Viewer))
	equal(t, " 1 trades 2 lots, 1000 = 500 + 500 (450 + 50), mine 500", nodes[b.id].Flow.String())
	equal(t, " 2 trades 4 lots, 2000 = 800 + 1200 (870 + 330), mine 800", nodes[f2.id].Flow.String())
	viewer, nodes := b.tree()
	equal(t, "gets 50, gives 10", "gets "+*viewer.Received+", gives "+*viewer.Given)
	equal(t, " 1 trades 2 lots, 1000 = hidden + 500 (450 + 50), mine 450", nodes[f2.id].Flow.String())
	p.requireSharesAddUp(old, a, b, f2, next)

	// Back again, then another rate, then to another F0.
	f2.becomes("F2", a, time.Now())
	wait()
	ingest(f2, "second-stay")
	wait()
	equal(t, http.StatusOK, p.superPost("/agreements/r1", fmt.Sprintf(`{"tenant_id":%q,"f0_tenant_user_id":%q,"f1_tenant_user_id":%q,"rate":"50"}`, old.tenant, old.id, a.id)))
	wait()
	ingest(f2, "lower-rate")
	next.becomes("F0", nil, time.Now())
	a.becomes("F1", next, time.Now())
	p.deal(next, &a.id, "50", time.Now())
	wait()
	ingest(f2, "next-f0")

	equal(t, "a-own first-stay lower-rate next-f0 second-stay", tickets(a.shares("")))
	equal(t, "a-own first-stay loose lower-rate second-stay under-b", tickets(old.shares("")), "the first F0 keeps his trades")
	p.requireShare(old, "lower-rate", "F0 500-0=500 held")
	p.requireShare(next, "next-f0", "F0 500-0=500 held")
	equal(t, "loose next-f0", tickets(next.shares("")), "the new one only his own")
	p.requireShare(next, "loose", "F2 0-0=0 none not_linked")
	p.requireShare(a, "second-stay", "F1 420-0=420 held")
	p.requireShare(a, "lower-rate", "F1 300-0=300 held")
	p.requireShare(f2, "lower-rate", "F2 200-0=200 held")
	code, body = p.do(old.token(), http.MethodGet, "/trades/next-f0", "")
	equal(t, http.StatusForbidden, code, body)
	equal(t, "downline 1 trades 2 lots, 1000 = 500 + 500 (300 + 200), mine 500", next.earnings("0").groups())
	equal(t, "downline 4 trades 8 lots, 4000 = hidden + 2400 (1440 + 960), mine 1440; own 1 trades 2 lots, 1000 = hidden + 700 (700 + 0), mine 700", a.earnings("0").groups())
	p.requireSharesAddUp(old, a, b, f2, next)
}

func TestPG_SharesThroughClawbackAndRelease(t *testing.T) {
	p := newPgEnv(t)
	f0, f1, f2 := p.branch()
	everyone := []*pgMember{f0, f1, f2}
	claw := func(id, ticket, amount string) {
		t.Helper()
		code, body := f0.clawback(id, ticket, amount, "USD")
		equal(t, http.StatusOK, code, body)
	}
	for _, ticket := range []string{"early", "early-full", "late", "late-full"} {
		f2.trade(ticket, "2", yesterday())
	}
	f1.trade("own", "1", yesterday())
	f0.trade0("f0-own")
	claw("cb-early", "early", "200")
	claw("cb-early-full", "early-full", "1000")
	p.requireShare(f1, "early", "F1 420-84=336 held")
	p.requireShare(f1, "cb-early", "F1 -84-0=-84 held")
	p.requireShare(f2, "early-full", "F2 280-280=0 recalled")
	p.requireSharesAddUp(everyone...)

	f0.settleAll("4800")
	p.requireShare(f2, "early", "F2 280-56=224 released")
	p.requireShare(f0, "late", "F0 300-0=300 released")
	claw("cb-late", "late", "0.000001") // too small to reach everyone
	claw("cb-late-2", "late", "100")
	claw("cb-late-full", "late-full", "1000")
	p.requireShare(f2, "late", "F2 280-28=252 released")
	p.requireShare(f1, "late-full", "F1 420-420=0 recalled")
	p.requireShare(f2, "cb-late-full", "F2 -280-0=-280 released")
	p.requireSharesAddUp(everyone...)
	equal(t, "downline 4 trades 8 lots, 1699.999999 = 509.999999 + 1190 (714 + 476), mine 509.999999; "+
		"agent_own 1 trades 1 lots, 1000 = 300 + 700 (700 + 0), mine 300; own 1 trades 1 lots, 1000 = 1000 + 0 (0 + 0), mine 1000", f0.earnings("0").groups())
	equal(t, "59.5", f2.earnings("0").PerLot.String())

	// The F0's strip: his own part after recalls, next to all that the broker took back.
	var strip struct {
		Metrics struct {
			ActualProfit              decimal.Decimal
			ActualProfitChangePercent *decimal.Decimal
		}
		Network struct{ ClawbackAmount decimal.Decimal }
	}
	f0.read("/analytics/overview", &strip)
	equal(t, "1809.999999 2300.000001", strip.Metrics.ActualProfit.String()+" "+strip.Network.ClawbackAmount.String())
	p.exec(`UPDATE commission_transactions SET created_at = created_at - INTERVAL '40 days' WHERE beneficiary_tenant_user_id = $1 AND commission_amount = 1000`, f0.id)
	f0.read("/analytics/overview", &strip)
	equal(t, "809.999999 -19", strip.Metrics.ActualProfit.String()+" "+strip.Metrics.ActualProfitChangePercent.String())
	p.exec(`UPDATE commission_transactions SET created_at = created_at + INTERVAL '40 days' WHERE beneficiary_tenant_user_id = $1 AND commission_amount = 1000`, f0.id)

	// Dates are those of Zentrix, not of the trade.
	var detail struct {
		StatementAt time.Time
		ClosedAt    time.Time
		Clawback    struct {
			At        time.Time
			Reference string
		}
		Mine struct{ ReleasedAt *time.Time }
	}
	raw := f1.read("/trades/cb-late", &detail)
	for name, at := range map[string]time.Time{"statement": detail.StatementAt, "clawback": detail.Clawback.At, "release": *detail.Mine.ReleasedAt} {
		if time.Since(at) > time.Hour {
			t.Fatal(name, "time", at, raw)
		}
	}
	equal(t, "cb-late-2", detail.Clawback.Reference)
	equal(t, true, time.Since(detail.ClosedAt) > time.Hour)
	f2.trade("waiting", "1", time.Now())
	contains(t, f1.read("/trades/waiting", nil), `"releasedAt":null`)

	// Everyone is told what the latest recall cost him, not what it cost the broker.
	for m, want := range map[*pgMember]string{f0: "-300", f1: "-420", f2: "-280"} {
		var o struct {
			Actions []struct{ Kind, Ticket, Amount string }
		}
		m.read("/analytics/overview", &o)
		got := ""
		for _, action := range o.Actions {
			if action.Kind == "clawback" {
				got += action.Ticket + " " + action.Amount
			}
		}
		equal(t, "cb-late-full "+want, got)
	}
}

// trade0 is an F0's own trade; the members of pgEnv.member have no account.
func (m *pgMember) trade0(ticket string) {
	m.p.t.Helper()
	m.p.exec(`INSERT INTO trading_accounts (id, tenant_id, tenant_user_id, account_number) VALUES ($1, $2, $1, 'f0')`, m.id, m.tenant)
	m.trade(ticket, "1", yesterday())
}

func TestPG_SharesTellWhyTheyAreZero(t *testing.T) {
	p := newPgEnv(t)
	f0 := p.member("1")
	linked := time.Now().UTC().Add(-48 * time.Hour)
	noR1, noR2, zero := f0.child("F1", linked), f0.child("F1", linked), f0.child("F1", linked)
	p.deal(noR1, nil, "40", linked)
	p.deal(f0, &noR2.id, "70", linked)
	p.deal(f0, &zero.id, "0", linked)
	x, y, z := noR1.child("F2", linked), noR2.child("F2", linked), zero.child("F2", linked)
	loose := f0.outsider()
	loose.becomes("F2", f0, linked) // no agent
	x.trade("no-r1", "1", yesterday())
	noR1.trade("no-r1-own", "1", yesterday())
	y.trade("no-r2", "1", yesterday())
	z.trade("zero", "1", yesterday())
	zero.trade("zero-own", "1", yesterday())
	loose.trade("loose", "1", yesterday())
	x.trade("before-link", "1", linked.Add(-time.Hour))
	unowned := p.account(f0.tenant, nil)
	p.unownedTrade(f0.tenant, unowned, "unowned", yesterday())
	// Claimed later: it waits until the next run gives it to his branch.
	p.exec(`UPDATE trading_accounts SET tenant_user_id = $2 WHERE id = $1`, unowned, y.id)

	for _, tc := range []struct {
		m            *pgMember
		ticket, want string
	}{
		{f0, "no-r1", "F0 1000-0=1000 held"},
		{noR1, "no-r1", "F1 0-0=0 none no_deal_r1"},
		{noR1, "no-r1-own", "F1 0-0=0 none no_deal_r1"},
		{x, "no-r1", "F2 0-0=0 none no_rebate"},
		{noR2, "no-r2", "F1 700-0=700 held"},
		{y, "no-r2", "F2 0-0=0 none no_rebate"},
		{zero, "zero", "F1 0-0=0 none zero_rate"},
		{z, "zero", "F2 0-0=0 none no_rebate"},
		{loose, "loose", "F2 0-0=0 none not_linked"},
		{x, "before-link", "F2 0-0=0 none no_rebate"},
		{y, "unowned", "F2 0-0=0 none waiting"},
	} {
		p.requireShare(tc.m, tc.ticket, tc.want)
	}
	if _, shown := noR2.shares("")["unowned"]; shown {
		t.Fatal("a waiting trade is shown to the agent")
	}
	p.splitWaiting()
	p.requireShare(noR2, "unowned", "F1 700-0=700 held")
	equal(t, "before-link no-r1 no-r1-own", tickets(f0.shares("&agentId="+noR1.id.String())), "nobody was paid as the F1")
	equal(t, "downline 3 trades 3 lots, 3000 = 1600 + 1400 (1400 + 0), mine 1600; agent_own 1 trades 1 lots, 1000 = 1000 + 0 (0 + 0), mine 1000; "+
		"unsplit 4 trades 4 lots, 4000 = 4000 + 0 (0 + 0), mine 4000", f0.earnings("0").groups())
	_, nodes := f0.tree()
	equal(t, " 3 trades 3 lots, 3000 = 3000 + 0 (0 + 0), mine 3000", nodes[noR1.id].Flow.String())
	p.requireSharesAddUp(f0, noR1, noR2, zero, x, y, z, loose)

	viewer, _ := noR1.tree()
	equal(t, true, viewer.Received == nil && *viewer.Given == "40")
	contains(t, noR1.read("/tree/"+noR1.path(), nil), `"received_rate":null`)
}

func TestPG_EarningsPeriodIsByCloseTime(t *testing.T) {
	p := newPgEnv(t)
	f0, f1, f2 := p.branch()
	now := time.Now().UTC()
	p.exec(`UPDATE tenant_users SET linked_at = $2 WHERE tenant_id = $1 AND linked_at IS NOT NULL`, f0.tenant, now.AddDate(-1, 0, 0))
	p.exec(`UPDATE commission_agreements SET effective_from = $2 WHERE tenant_id = $1`, f0.tenant, now.AddDate(-1, 0, 0))
	for ticket, days := range map[string]int{"d1": 1, "d8": 8, "d40": 40, "d200": 200} {
		f2.trade(ticket, "1", now.AddDate(0, 0, -days))
	}
	for _, id := range []string{"d8", "d200"} { // a recall counts where its trade does
		code, body := f0.clawback("cb-"+id, id, "500", "USD")
		equal(t, http.StatusOK, code, body)
	}
	for days, want := range map[string]string{"7": "1 trades 420", "30": "2 trades 630", "": "2 trades 630", "90": "3 trades 1050", "0": "4 trades 1260"} {
		e := f1.earnings(days)
		equal(t, want, fmt.Sprintf("%d trades %s", e.Trades, e.Mine.Net), days)
	}
	for _, days := range []string{"1", "-7", "x"} {
		code, body := p.do(f1.token(), http.MethodGet, "/earnings/summary?days="+days, "")
		equal(t, http.StatusBadRequest, code, body)
	}
}

// What a member may not know is absent from the raw JSON, not merely unnamed.
func TestPG_RawResponsesKeepTheUplineHidden(t *testing.T) {
	p := newPgEnv(t)
	f0, f1, f2 := p.branch()
	f2.trade("t", "2", yesterday())
	code, body := f0.clawback("cb", "t", "100", "USD")
	equal(t, http.StatusOK, code, body)
	// The trade and its recall: F0 300 - 30, F1 420 - 42, F2 280 - 28.
	for _, tc := range []struct {
		name   string
		m      *pgMember
		paths  []string
		keys   []string
		values []string
	}{
		{"F2", f2, []string{"/trades", "/trades/t", "/trades/cb", "/trades/" + f2.path(), "/trades/" + f2.path() + "/t", "/earnings/summary", "/earnings/summary?days=0", "/analytics/overview"},
			[]string{"split", "splitRates", "branchAmount", "traderRate", "recipients", "sum", "groups", "topAgents", "topTraders", "r1", "r2", "r1Rate", "r2Rate", "master", "agent", "trader", "branch", "flow"},
			[]string{"1000", "900", "300", "30", "270", "420", "42", "378", "700", "70", "630", "40", "60"}},
		{"F1", f1, []string{"/trades", "/trades/t", "/trades/cb", "/trades/" + f1.path(), "/trades/" + f1.path() + "/t", "/earnings/summary", "/earnings/summary?days=0", "/analytics/overview", "/tree/" + f1.path()},
			[]string{"splitRates", "master", "topAgents", "r1Rate", "branch_rebate", "viewer_commission", "f1"},
			[]string{"300", "30", "270", "-30"}},
	} {
		for _, path := range tc.paths {
			var data any
			raw := tc.m.read(path, &data)
			var walk func(v any)
			walk = func(v any) {
				switch v := v.(type) {
				case map[string]any:
					for key, child := range v {
						if slices.Contains(tc.keys, key) {
							t.Errorf("%s reads %q on %s: %s", tc.name, key, path, raw)
						}
						walk(child)
					}
				case []any:
					for _, child := range v {
						walk(child)
					}
				case string:
					if slices.Contains(tc.values, strings.TrimPrefix(v, "-")) {
						t.Errorf("%s reads %s on %s: %s", tc.name, v, path, raw)
					}
				}
			}
			walk(data)
			if strings.Contains(raw, f0.id.String()) || (tc.m == f2 && strings.Contains(raw, f1.id.String())) {
				t.Errorf("%s reads who his upline is on %s: %s", tc.name, path, raw)
			}
		}
	}
	code, body = p.do(f2.token(), http.MethodGet, "/tree/"+f2.path(), "")
	equal(t, http.StatusForbidden, code, body)
}

// booked writes a trade or recall of f2 as it is stored after its platform fee was taken out, with the held shares of f0, f1 and f2.
func (p *pgEnv) booked(f0, f1, f2 *pgMember, ticket, original, currency, amount, rebate, fee string, shares ...string) {
	p.t.Helper()
	kind, lots := "TRADE", "50"
	if original != "" {
		kind, lots = "CLAWBACK", "0"
	}
	id := uuid.New()
	p.exec(`INSERT INTO transactions (id, tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type, original_transaction_id, symbol, lots, close_time,
			rebate_amount, rebate_currency, rebate_usd, platform_fee_usd, platform_fee_per_lot, platform_fee_held, status, f0_tenant_user_id, f1_tenant_user_id)
		VALUES ($1, $2, $3, $3, $4, $5, (SELECT id FROM transactions WHERE tenant_id = $2 AND external_transaction_id = NULLIF($6, '')), 'XAUUSD', $7::numeric, $8,
			$9::numeric, $10, $11::numeric, $12::numeric, 2.5, TRUE, 'PROCESSED', $13, $14)`,
		id, f0.tenant, f2.id, ticket, kind, original, lots, yesterday(), amount, currency, rebate, fee, f0.id, f1.id)
	for i, share := range shares {
		m := []*pgMember{f0, f1, f2}[i]
		p.exec(`INSERT INTO commission_transactions (tenant_id, transaction_id, beneficiary_tenant_user_id, role, r1_used, r2_used, base_amount, commission_amount, held)
			VALUES ($1, $2, $3, $4, 70, 40, $5::numeric, $6::numeric, TRUE)`, f0.tenant, id, m.id, []string{"F0", "F1", "F2"}[i], rebate, share)
		p.exec(`INSERT INTO wallet_accounts (tenant_id, tenant_user_id) SELECT $1, $2 WHERE NOT EXISTS (SELECT 1 FROM wallet_accounts WHERE tenant_user_id = $2)`, f0.tenant, m.id)
		p.exec(`UPDATE wallet_accounts SET held_balance = held_balance + $2::numeric WHERE tenant_user_id = $1`, m.id, share)
	}
}

// The example of user-spec 4.7: the broker pays 1000 and recalls 200, but members split 875 and lose 175.
func TestPG_MembersSeeOnlyWhatIsLeftAfterThePlatformFee(t *testing.T) {
	p := newPgEnv(t)
	f0, f1, f2 := p.branch()
	p.booked(f0, f1, f2, "t", "", "USD", "1000", "1000", "125", "262.5", "367.5", "245")
	p.booked(f0, f1, f2, "cb", "t", "USD", "-200", "-200", "-25", "-52.5", "-73.5", "-49")
	// A cent account: the broker's own amount is in cents.
	p.booked(f0, f1, f2, "cent", "", "USC", "1000", "10", "1.25", "2.625", "3.675", "2.45")
	// The fee took the whole rebate, so the recall took nothing from the members.
	p.booked(f0, f1, f2, "all-fee", "", "USD", "99", "99", "99")
	p.booked(f0, f1, f2, "cb-all-fee", "all-fee", "USD", "-33", "-33", "-33")

	p.requireSharesAddUp(f0, f1, f2)
	for _, tc := range []struct {
		m                  *pgMember
		trade, cb, allFee  string
		listed, listedCent string // rebateUsd
	}{
		{f0, "F0 262.5-52.5=210 held", "F0 -52.5-0=-52.5 held", "F0 0-0=0 none no_rebate", "875", "8.75"},
		{f1, "F1 367.5-73.5=294 held", "F1 -73.5-0=-73.5 held", "F1 0-0=0 none no_rebate", "612.5", "6.125"},
		{f2, "F2 245-49=196 held", "F2 -49-0=-49 held", "F2 0-0=0 none no_rebate", "245", "2.45"},
	} {
		equal(t, "all-fee cb cent t", tickets(tc.m.shares("")))
		p.requireShare(tc.m, "t", tc.trade)
		p.requireShare(tc.m, "cb", tc.cb)
		p.requireShare(tc.m, "all-fee", tc.allFee)
		raw := tc.m.read("/trades", nil)
		contains(t, raw, `"rebateUsd":"`+tc.listed+`"`)
		contains(t, raw, `"rebateUsd":"`+tc.listedCent+`"`)
	}
	same(t, decimal.RequireFromString("875"), f0.shares("")["t"].Split.Total)
	same(t, decimal.RequireFromString("-175"), f1.shares("")["cb"].Split.Total)
	same(t, decimal.RequireFromString("8.75"), f1.shares("")["cent"].Split.Total)

	_, nodes := f0.tree()
	equal(t, "708.75 212.625", nodes[f1.id].BranchRebate.String()+" "+nodes[f1.id].Viewer.String())
	equal(t, " 2 trades 100 lots, 708.75 = 212.625 + 496.125 (297.675 + 198.45), mine 212.625", nodes[f1.id].Flow.String())
	equal(t, "downline 2 trades 100 lots, 708.75 = 212.625 + 496.125 (297.675 + 198.45), mine 212.625", f0.earnings("0").groups())
	var o struct {
		Network struct{ ClawbackAmount decimal.Decimal }
	}
	f0.read("/analytics/overview", &o)
	same(t, decimal.RequireFromString("175"), o.Network.ClawbackAmount)

	var detail struct {
		Commission decimal.Decimal
		Status     string
		Clawback   *struct{ RatePercent, Amount decimal.Decimal }
	}
	f0.read("/trades/t", &detail)
	equal(t, "875 partialClawback 20 175", fmt.Sprintf("%s %s %s %s", detail.Commission, detail.Status, detail.Clawback.RatePercent, detail.Clawback.Amount))
	f0.read("/trades/all-fee", &detail)
	equal(t, "0 settled true", fmt.Sprintf("%s %s %t", detail.Commission, detail.Status, detail.Clawback == nil))

	// Gross amounts, fees, the rate, and what is left of them after the recalls.
	hidden := []string{"1000", "800", "125", "200", "25", "2.5", "10", "1.25", "99", "66", "33", "810", "876", "1010", "1109", "101.25", "126.25"}
	operator := p.admin("OPERATOR", f0.tenant)
	for _, m := range []*pgMember{f0, f1, f2} {
		raw := map[string]string{}
		for _, path := range []string{"/trades", "/trades/t", "/trades/cb", "/trades/cent", "/trades/all-fee", "/trades/" + m.path(), "/earnings/summary?days=0", "/analytics/overview",
			"/ledger", "/balances/" + m.path(), "/tree/" + m.path()} {
			if m != f2 || !strings.HasPrefix(path, "/tree/") {
				raw[path] = m.read(path, nil)
			}
		}
		code, body := p.call(operator, http.MethodGet, "/trades/"+m.path(), "")
		equal(t, http.StatusOK, code, body)
		raw["an operator's view"] = body
		for path, body := range raw {
			if strings.Contains(strings.ToLower(body), "platform") {
				t.Errorf("%s names the fee: %s", path, body)
			}
			for _, amount := range hidden {
				if strings.Contains(body, `"`+amount+`"`) || strings.Contains(body, `"-`+amount+`"`) {
					t.Errorf("%s shows %s: %s", path, amount, body)
				}
			}
		}
	}
}
