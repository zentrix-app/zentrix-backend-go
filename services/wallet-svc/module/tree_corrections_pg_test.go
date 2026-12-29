//go:build pgintegration

package module

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
)

// The broker dates its corrections back, so they reach positions that are history already.

func hoursAgo(h float64) time.Time {
	return time.Now().UTC().Truncate(time.Second).Add(-time.Duration(h * float64(time.Hour)))
}

// repeated is a line broker-svc finds unchanged: only its report time moves.
func (m *pgMember) repeated() {
	m.p.t.Helper()
	m.p.exec(`UPDATE broker_clients SET tier_reported_at = clock_timestamp() WHERE tenant_id = $1 AND external_client_id = $2`, m.tenant, m.id.String())
}

func TestPG_MistakenF0IsTakenBack(t *testing.T) {
	for name, correct := range map[string]func(right, wrong *pgMember, at time.Time){
		"named as the upline": func(right, wrong *pgMember, at time.Time) { wrong.reported("F1", right, at) },
		"repeated":            func(right, wrong *pgMember, at time.Time) { wrong.reported("F2", nil, at); right.repeated() },
	} {
		t.Run(name, func(t *testing.T) {
			p := newPgEnv(t)
			right, f1, f2 := p.branch() // 70 / 40
			right.reported("F0", nil, hoursAgo(48))
			p.sync(right.tenant)
			wrong := right.outsider()
			wrong.becomes("F0", nil, hoursAgo(4))
			f2.trade("mistaken", "1", hoursAgo(3))
			p.requireShares(right.tenant, "mistaken", map[*pgMember]string{wrong: "300", f1: "420", f2: "280"})

			correct(right, wrong, hoursAgo(2))
			f2.trade("corrected", "1", hoursAgo(1))
			equal(t, "F0", right.place())
			equal(t, "", p.problem(right.tenant, wrong.id.String()))
			p.requireShares(right.tenant, "corrected", map[*pgMember]string{right: "300", f1: "420", f2: "280"})
			p.requireTree(right.tenant)
			p.requireSplitsAddUp(right.tenant)
		})
	}
}

// Taking the place from the current F0 does not give it to whoever had it once.
func TestPG_ReplacedF0DoesNotComeBackByItself(t *testing.T) {
	p := newPgEnv(t)
	first, _, _ := p.branch()
	first.reported("F0", nil, hoursAgo(48))
	p.sync(first.tenant)
	second := first.outsider()
	second.becomes("F0", nil, hoursAgo(4))
	second.reported("F2", nil, hoursAgo(2))
	p.sync(first.tenant)
	equal(t, "F2, F0 no_f0", first.place()+", "+second.place()+" "+p.problem(first.tenant, second.id.String()))
}

func TestPG_TraderBecomesTheF0WhileHisAgentLeaves(t *testing.T) {
	p := newPgEnv(t)
	old, a, x := p.branch()
	x.reported("F0", nil, hoursAgo(5))
	a.reported("F2", nil, hoursAgo(3))
	p.sync(old.tenant)
	equal(t, "F2, F2, F0", old.place()+", "+a.place()+", "+x.place())
	x.trade("own", "1", hoursAgo(1))
	p.requireShares(old.tenant, "own", map[*pgMember]string{x: "1000"})
	p.requireTree(old.tenant)
}

func TestPG_BackdatedDemotionReachesTradersWhoLeft(t *testing.T) {
	p := newPgEnv(t)
	f0, a, x := p.branch() // 70 / 40
	b := f0.child("F1", hoursAgo(48))
	p.agree(f0, b, "50", "10", hoursAgo(48))
	x.becomes("F2", b, hoursAgo(3))
	a.becomes("F2", nil, hoursAgo(5))

	x.trade("under-a", "1", hoursAgo(6))
	x.trade("no-agent", "1", hoursAgo(4))
	x.trade("under-b", "1", hoursAgo(1))
	p.requireShares(f0.tenant, "under-a", map[*pgMember]string{f0: "300", a: "420", x: "280"})
	p.requireShares(f0.tenant, "no-agent", map[*pgMember]string{f0: "1000"})
	p.requireShares(f0.tenant, "under-b", map[*pgMember]string{f0: "500", b: "450", x: "50"})
	p.requireTree(f0.tenant)
}

func TestPG_BackdatedF0KeepsTheDealsOfAnF1WhoLeft(t *testing.T) {
	p := newPgEnv(t)
	old, a, x := p.branch() // 70 / 40
	a.becomes("F2", nil, hoursAgo(3))
	next := old.outsider()
	next.becomes("F0", nil, hoursAgo(5))

	x.trade("old-f0", "1", hoursAgo(6))
	x.trade("new-f0", "1", hoursAgo(4))
	x.trade("no-agent", "1", hoursAgo(1))
	p.requireShares(old.tenant, "old-f0", map[*pgMember]string{old: "300", a: "420", x: "280"})
	p.requireShares(old.tenant, "new-f0", map[*pgMember]string{next: "300", a: "420", x: "280"})
	p.requireShares(old.tenant, "no-agent", map[*pgMember]string{next: "1000"})
	p.requireTree(old.tenant)
}

func TestPG_FirstPositionIncludesItsSecond(t *testing.T) {
	p := newPgEnv(t)
	f0, _, _ := p.branch()
	agent, trader := f0.outsider(), f0.outsider()
	p.exec(`UPDATE tenant_users SET created_at = NOW() - INTERVAL '1 day' WHERE id = ANY($1)`, []uuid.UUID{agent.id, trader.id})
	second := hoursAgo(2)
	agent.becomes("F1", f0, second.Add(500*time.Millisecond))
	p.agree(f0, agent, "70", "40", second)
	trader.becomes("F2", agent, second.Add(500*time.Millisecond))
	trader.trade("same-second", "1", second)
	p.requireShares(f0.tenant, "same-second", map[*pgMember]string{f0: "300", agent: "420", trader: "280"})
}

// The old F1 gave everything to his F2s and so has no share: the trade is still his branch's.
func TestPG_NewF1SeesNoTradeOfAnF1WithoutAShare(t *testing.T) {
	for name, deal := range map[string][2]string{"gave all away": {"70", "100"}, "got nothing": {"0", "40"}, "no deal": {}} {
		t.Run(name, func(t *testing.T) {
			p := newPgEnv(t)
			f0 := p.member("1")
			f0.role("F0")
			a, b := f0.child("F1", hoursAgo(48)), f0.child("F1", hoursAgo(48))
			x := a.child("F2", hoursAgo(48))
			if deal[0] != "" {
				p.agree(f0, a, deal[0], deal[1], hoursAgo(48))
			}
			x.trade("old", "3", hoursAgo(2))
			code, body := f0.clawback("cb-old", "old", "100", "USD")
			equal(t, http.StatusOK, code, body)
			x.becomes("F2", b, hoursAgo(5)) // reported after the trade was split

			code, body = p.do(b.token(), http.MethodGet, "/trades/old", "")
			equal(t, http.StatusForbidden, code, body)
			equal(t, 0, len(b.listed(50)))
			_, nodes := b.tree()
			equal(t, "0", nodes[x.id].TotalLots.String())
		})
	}
}

// A link reported after the split: the trade was never under an F1, whatever the tree says now.
func TestPG_LateLinkIsToldAsNotLinked(t *testing.T) {
	p := newPgEnv(t)
	f0, a, _ := p.branch()
	x := f0.outsider()
	x.trade("early", "1", hoursAgo(2))
	x.becomes("F2", a, hoursAgo(5))
	p.requireShares(f0.tenant, "early", map[*pgMember]string{f0: "1000"})
	equal(t, "not_linked not_linked", *a.shares("")["early"].Mine.ZeroReason+" "+*x.shares("")["early"].Mine.ZeroReason)
}

func TestPG_R1ChangesWhileANewF0IsDatedAhead(t *testing.T) {
	p := newPgEnv(t)
	old, a, _ := p.branch()
	next := old.outsider()
	next.becomes("F0", nil, time.Now().UTC().Add(4*time.Minute))
	for _, rate := range []string{"60", "55"} {
		equal(t, http.StatusOK, p.superPost("/agreements/r1", fmt.Sprintf(`{"tenant_id":%q,"f0_tenant_user_id":%q,"f1_tenant_user_id":%q,"rate":%q}`, old.tenant, next.id, a.id, rate)))
	}
	equal(t, "55", p.text(`SELECT trim_scale(rate)::text FROM commission_agreements WHERE child_tenant_user_id = $1 AND effective_to IS NULL`, a.id))
}

// Whatever the broker corrects and however far back, every trade finds an upline that was one, and the deals follow the F0.
func TestPG_RandomCorrectionsKeepThePastConsistent(t *testing.T) {
	p := newPgEnv(t)
	for seed := range uint64(5) {
		rnd := rand.New(rand.NewPCG(seed, 1))
		f0, a, x := p.branch()
		people := []*pgMember{f0, a, x, f0.child("F1", hoursAgo(48)), a.child("F2", hoursAgo(48)), f0.outsider(), f0.outsider()}
		p.agree(f0, people[3], "70", "40", hoursAgo(48))
		p.exec(`INSERT INTO trading_accounts (id, tenant_id, tenant_user_id, account_number, platform, account_type) VALUES ($1, $2, $1, $3, 'MT5', 'STANDARD')`, f0.id, f0.tenant, f0.id.String()[:12])
		pick := func() *pgMember { return people[rnd.IntN(len(people))] }
		for range 25 {
			at, m, upline := hoursAgo(20*rnd.Float64()), pick(), pick()
			switch rnd.IntN(6) {
			case 0:
				m.reported("F0", nil, at)
			case 1:
				m.reported("F2", nil, at)
			case 2, 3:
				if m != upline {
					m.reported("F1", upline, at)
				}
			default:
				if m != upline {
					m.reported("F2", upline, at)
				}
			}
			p.sync(f0.tenant)
		}
		p.requireTree(f0.tenant)
		for i, m := range people {
			for h := range 14 {
				m.trade(fmt.Sprintf("%d-%d-%d", seed, i, h), "1", hoursAgo(float64(h)*1.5))
			}
		}
		p.requireSplitsAddUp(f0.tenant)
		// An F1 of the split was under the F0 who was paid, and had his deal with him.
		equal(t, 0, p.count(`SELECT COUNT(*) FROM transactions t JOIN commission_transactions c ON c.transaction_id = t.id AND c.role = 'F0'
			LEFT JOIN commission_agreements r1 ON r1.id = c.r1_agreement_id
			WHERE t.tenant_id = $1 AND r1.id IS NOT NULL AND (r1.parent_tenant_user_id <> c.beneficiary_tenant_user_id OR r1.child_tenant_user_id <> t.f1_tenant_user_id)`, f0.tenant))
		// The F0 of a split trade is whoever would keep an unlinked one of the same time.
		equal(t, 0, p.count(`SELECT COUNT(*) FROM (
			SELECT t.close_time FROM transactions t JOIN commission_transactions c ON c.transaction_id = t.id AND c.role = 'F0'
			WHERE t.tenant_id = $1 GROUP BY 1 HAVING COUNT(DISTINCT c.beneficiary_tenant_user_id) > 1) x`, f0.tenant), "two F0s at one time, seed", seed)
	}
}
