//go:build pgintegration

package module

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/worker"
)

func (p *pgEnv) tree() *service.TreeSyncService {
	return service.NewTreeSyncService(repository.NewTransactionManager(p.db), repository.NewTenantUserRepository(p.db),
		repository.NewBrokerTreeRepository(p.db), repository.NewAgreementRepository(p.db), service.NewNotifier(database.NewOutboxRepository(p.db)))
}

func (p *pgEnv) sync(tenant uuid.UUID) {
	p.t.Helper()
	if err := p.tree().Sync(context.Background(), tenant); err != nil {
		p.t.Fatal(err)
	}
}

// report stores what broker-svc would for one changed client line; an empty parent is none.
func (p *pgEnv) report(tenant uuid.UUID, client, tier, parent string, since time.Time) {
	p.t.Helper()
	p.exec(`INSERT INTO broker_clients (tenant_id, external_client_id, reported_at, tier, parent_client_id, tier_since, tier_reported_at, tier_pending)
		VALUES ($1, $2, clock_timestamp(), $3, NULLIF($4, ''), $5, clock_timestamp(), TRUE)
		ON CONFLICT (tenant_id, external_client_id) DO UPDATE SET tier = EXCLUDED.tier, parent_client_id = EXCLUDED.parent_client_id,
			tier_since = EXCLUDED.tier_since, tier_reported_at = EXCLUDED.tier_reported_at, tier_pending = TRUE, tier_problem = NULL`,
		tenant, client, tier, parent, since)
}

// becomes reports a new position of a member and applies it.
func (m *pgMember) becomes(tier string, upline *pgMember, since time.Time) {
	m.p.t.Helper()
	m.reported(tier, upline, since)
	m.p.sync(m.tenant)
	equal(m.p.t, "", m.p.problem(m.tenant, m.id.String()), "problem")
}

func (m *pgMember) reported(tier string, upline *pgMember, since time.Time) {
	m.p.t.Helper()
	parent := ""
	if upline != nil {
		parent = upline.id.String()
	}
	m.p.report(m.tenant, m.id.String(), tier, parent, since)
}

func (p *pgEnv) problem(tenant uuid.UUID, client string) string {
	p.t.Helper()
	return p.text(`SELECT CASE WHEN tier_pending THEN COALESCE(tier_problem, 'pending') ELSE COALESCE('not pending but ' || tier_problem, '') END
		FROM broker_clients WHERE tenant_id = $1 AND external_client_id = $2`, tenant, client)
}

func (p *pgEnv) tenant() uuid.UUID {
	p.t.Helper()
	id := uuid.New()
	p.exec(`INSERT INTO tenants (id, code, name) VALUES ($1, $2, 'pg')`, id, id.String())
	return id
}

// clientMember is the membership of a broker client.
func (p *pgEnv) clientMember(tenant uuid.UUID, client string) *pgMember {
	p.t.Helper()
	m := &pgMember{p: p, tenant: tenant}
	p.scan(&m.id, `SELECT id FROM tenant_users WHERE tenant_id = $1 AND external_user_uuid = $2`, tenant, client)
	p.scan(&m.userID, `SELECT user_id FROM tenant_users WHERE id = $1`, m.id)
	return m
}

func (p *pgEnv) clientAccount(tenant uuid.UUID, client string) uuid.UUID {
	p.t.Helper()
	id := p.account(tenant, nil)
	p.exec(`UPDATE trading_accounts SET external_client_id = $2 WHERE id = $1`, id, client)
	return id
}

// deliver hands the worker a trade of 1000 USD that names no owner, as broker-svc sends it for an unclaimed account.
func (p *pgEnv) deliver(tenant, account uuid.UUID, ticket string, closed time.Time) error {
	raw, err := json.Marshal(contracts.RebateEvent{
		SchemaVersion: contracts.CurrentSchemaVersion, Type: contracts.RebateEventTrade, TenantID: tenant,
		Trade: &contracts.TradeClosed{TradingAccountID: account, AccountNumber: account.String()[:12], Ticket: ticket, Symbol: "XAUUSD",
			Lots: decimal.NewFromInt(1), CloseTime: closed.UTC(), RebateAmount: decimal.NewFromInt(1000), RebateCurrency: "USD"},
	})
	if err != nil {
		return err
	}
	return p.tradeWorker().Handle(context.Background(), ticket, raw)
}

func (p *pgEnv) mustDeliver(tenant, account uuid.UUID, ticket string, closed time.Time) {
	p.t.Helper()
	if err := p.deliver(tenant, account, ticket, closed); err != nil {
		p.t.Fatal(ticket, err)
	}
}

// requireSplitsAddUp proves that nobody's money was lost or invented, however often the tree changed.
func (p *pgEnv) requireSplitsAddUp(tenant uuid.UUID) {
	p.t.Helper()
	equal(p.t, 0, p.count(`SELECT COUNT(*) FROM transactions t WHERE t.tenant_id = $1
		AND t.rebate_usd <> (SELECT COALESCE(SUM(commission_amount), 0) FROM commission_transactions WHERE transaction_id = t.id)`, tenant), "shares differ from the rebate")
}

// place describes a member as "role under parent since time".
func (m *pgMember) place() string {
	return m.p.text(`SELECT role || COALESCE(' under ' || (SELECT external_user_uuid FROM tenant_users WHERE id = tu.parent_tenant_user_id), '')
		FROM tenant_users tu WHERE id = $1`, m.id)
}

func TestPG_FirstReportPaysPeopleWhoNeverSignedIn(t *testing.T) {
	p := newPgEnv(t)
	tenant, since := p.tenant(), time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	// One report in any order.
	p.report(tenant, "hung", "F2", "lan", since)
	p.report(tenant, "lan", "F1", "minh", since)
	p.report(tenant, "minh", "F0", "", since)
	account := p.clientAccount(tenant, "hung")
	p.mustDeliver(tenant, account, "no-deal", since)

	minh, lan, hung := p.clientMember(tenant, "minh"), p.clientMember(tenant, "lan"), p.clientMember(tenant, "hung")
	equal(t, "F0, F1 under minh, F2 under lan", minh.place()+", "+lan.place()+", "+hung.place())
	p.requireTree(tenant)
	p.requireShares(tenant, "no-deal", map[*pgMember]string{minh: "1000"})
	equal(t, 1, p.count(`SELECT COUNT(*) FROM trading_accounts WHERE id = $1 AND tenant_user_id = $2`, account, hung.id))

	p.agree(minh, lan, "70", "40", since)
	p.mustDeliver(tenant, account, "same-moment", since)
	p.requireShares(tenant, "same-moment", map[*pgMember]string{minh: "300", lan: "420", hung: "280"})
	equal(t, "1300 420 280", minh.held()+" "+lan.held()+" "+hung.held())
	p.mustDeliver(tenant, account, "before", since.Add(-time.Second))
	p.requireShares(tenant, "before", map[*pgMember]string{minh: "1000"})
	p.requireSplitsAddUp(tenant)

	equal(t, 3, p.count(`SELECT COUNT(*) FROM tenant_users tu JOIN users u ON u.id = tu.user_id
		WHERE tu.tenant_id = $1 AND u.email = 'client.' || tu.id || '@unclaimed.invalid' AND u.last_login_at IS NULL AND NOT u.email_verified`, tenant))
	_, tree := p.do(minh.token(), http.MethodGet, "/tree/"+minh.path(), "")
	contains(t, tree, `"signed_in":false`)
	contains(t, tree, `"user_name":"lan"`)
	for _, hidden := range []string{".invalid", "referral_code"} {
		if strings.Contains(tree, hidden) {
			t.Fatal("the tree shows", hidden, tree)
		}
	}
	equal(t, 1, p.notices(minh, "MEMBER_LINKED"))
	equal(t, 0, p.notices(hung, "BRANCH_MOVED"), "a first place is no move")
}

func TestPG_ReportsMayArriveFromTheBottomUp(t *testing.T) {
	p := newPgEnv(t)
	tenant, since := p.tenant(), time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	p.report(tenant, "hung", "F2", "lan", since)
	p.sync(tenant)
	equal(t, "no_f0", p.problem(tenant, "hung"))
	p.report(tenant, "lan", "F1", "minh", since.Add(time.Second))
	p.sync(tenant)
	equal(t, "no_f0 no_f0", p.problem(tenant, "hung")+" "+p.problem(tenant, "lan"))
	p.report(tenant, "minh", "F0", "", since.Add(2*time.Second))
	p.sync(tenant)
	minh, lan, hung := p.clientMember(tenant, "minh"), p.clientMember(tenant, "lan"), p.clientMember(tenant, "hung")
	equal(t, "F0, F1 under minh, F2 under lan", minh.place()+", "+lan.place()+", "+hung.place())
	equal(t, 0, p.count(`SELECT COUNT(*) FROM broker_clients WHERE tenant_id = $1 AND (tier_pending OR tier_problem IS NOT NULL)`, tenant))
	p.requireTree(tenant)

	p.agree(minh, lan, "70", "40", since)
	hung.p.mustDeliver(tenant, p.clientAccount(tenant, "hung"), "t", since.Add(time.Second)) // Hung counts from when Lan was an F1
	p.requireShares(tenant, "t", map[*pgMember]string{minh: "300", lan: "420", hung: "280"})
}

func TestPG_TradeWaitsForTheFirstF0(t *testing.T) {
	p := newPgEnv(t)
	tenant := p.tenant()
	account, closed := p.clientAccount(tenant, "hung"), time.Now().UTC().Add(-time.Minute)
	if err := p.deliver(tenant, account, "t", closed); !errors.Is(err, service.ErrF0NotFound) {
		t.Fatal("the queue must keep the trade:", err)
	}
	equal(t, 0, p.count(`SELECT COUNT(*) FROM transactions WHERE tenant_id = $1`, tenant))
	p.report(tenant, "minh", "F0", "", closed.Add(time.Second))
	p.mustDeliver(tenant, account, "t", closed)
	p.requireShares(tenant, "t", map[*pgMember]string{p.clientMember(tenant, "minh"): "1000"})
}

func TestPG_UnknownParentIsAppliedOnceReported(t *testing.T) {
	p := newPgEnv(t)
	f0, a, f2 := p.branch()
	since := time.Now().UTC().Add(-time.Hour)
	f2.p.report(f0.tenant, f2.id.String(), "F2", "newcomer", since)
	p.report(f0.tenant, "stray", "F1", a.id.String(), since)
	p.report(f0.tenant, "deep", "F2", "stray", since)
	p.sync(f0.tenant)
	equal(t, "parent_unknown parent_not_f0 parent_not_f1", p.problem(f0.tenant, f2.id.String())+" "+p.problem(f0.tenant, "stray")+" "+p.problem(f0.tenant, "deep"))
	f2.trade("meanwhile", "1", time.Now())
	p.requireShares(f0.tenant, "meanwhile", map[*pgMember]string{f0: "300", a: "420", f2: "280"})

	p.report(f0.tenant, "newcomer", "F1", f0.id.String(), since)
	f2.trade("late", "1", since.Add(time.Minute)) // brings the new tree in by itself
	newcomer := p.clientMember(f0.tenant, "newcomer")
	equal(t, "F2 under newcomer", f2.place())
	p.requireShares(f0.tenant, "late", map[*pgMember]string{f0: "1000"})
	f2.trade("earlier", "1", since.Add(-time.Minute))
	p.requireShares(f0.tenant, "earlier", map[*pgMember]string{f0: "300", a: "420", f2: "280"})
	equal(t, 1, p.count(`SELECT COUNT(*) FROM commission_transactions c JOIN transactions t ON t.id = c.transaction_id
		WHERE t.external_transaction_id = 'meanwhile' AND c.beneficiary_tenant_user_id = $1`, a.id), "a split trade stays split")

	// The broker dated the move back: the new F1 still learns nothing of what the old one was paid for.
	equal(t, "late", tickets(newcomer.shares("")))
	code, body := p.do(newcomer.token(), http.MethodGet, "/trades/meanwhile", "")
	equal(t, http.StatusForbidden, code, body)
	_, nodes := newcomer.tree()
	equal(t, "1/0", fmt.Sprint(nodes[f2.id].TotalLots, "/", nodes[f2.id].TotalCommission))
	p.requireSplitsAddUp(f0.tenant)
	p.requireTree(f0.tenant)
}

func TestPG_ReplacedF0KeepsTheDealsOfTheBranches(t *testing.T) {
	p := newPgEnv(t)
	old, f1, f2 := p.branch()
	now := time.Now().UTC().Truncate(time.Second)
	// A rate changed after the date the broker gives: both rates move over, each for its own time.
	p.exec(`UPDATE commission_agreements SET effective_to = $3 WHERE parent_tenant_user_id = $1 AND child_tenant_user_id = $2`, old.id, f1.id, now.Add(-time.Hour))
	p.deal(old, &f1.id, "50", now.Add(-time.Hour))
	next := old.outsider()
	next.reported("F0", nil, now.Add(-2*time.Hour))
	old.reported("F1", next, now)
	f2.trade("first-rate", "1", now.Add(-90*time.Minute))
	f2.trade("second-rate", "1", now.Add(-time.Minute))
	f2.trade("old-f0", "1", now.Add(-3*time.Hour))
	p.requireShares(old.tenant, "first-rate", map[*pgMember]string{next: "300", f1: "420", f2: "280"})
	p.requireShares(old.tenant, "second-rate", map[*pgMember]string{next: "500", f1: "300", f2: "200"})
	p.requireShares(old.tenant, "old-f0", map[*pgMember]string{old: "300", f1: "420", f2: "280"})
	equal(t, "F0, F1 under "+next.id.String(), next.place()+", "+old.place())
	p.requireTree(old.tenant)
	p.requireSplitsAddUp(old.tenant)
}

func TestPG_PromotedAndDemotedAgent(t *testing.T) {
	p := newPgEnv(t)
	f0, a, hung := p.branch() // 70 / 40
	mai := a.child("F2", time.Now().UTC().Add(-48*time.Hour))
	hour := func(h int) time.Time { return time.Now().UTC().Truncate(time.Second).Add(time.Duration(h) * time.Hour) }

	hung.becomes("F1", f0, hour(-10)) // promoted, without any deal yet
	mai.becomes("F2", hung, hour(-9))
	p.agree(f0, hung, "50", "20", hour(-9))
	mai.trade("under-hung", "1", hour(-8))
	p.requireShares(f0.tenant, "under-hung", map[*pgMember]string{f0: "500", hung: "400", mai: "100"})

	hung.becomes("F2", a, hour(-6))
	equal(t, "F2 under "+a.id.String()+", F2", hung.place()+", "+mai.place())
	equal(t, "parent_not_f1", p.problem(f0.tenant, mai.id.String()), "waits for the broker's word")
	equal(t, 0, p.count(`SELECT COUNT(*) FROM commission_agreements WHERE $1 IN (parent_tenant_user_id, child_tenant_user_id) AND effective_to IS NULL`, hung.id))
	equal(t, 2, p.notices(mai, "BRANCH_MOVED"))
	mai.trade("alone", "1", hour(-5))
	mai.trade("under-hung-late", "1", hour(-7))
	hung.trade("under-a", "1", hour(-5))
	p.requireShares(f0.tenant, "alone", map[*pgMember]string{f0: "1000"})
	p.requireShares(f0.tenant, "under-hung-late", map[*pgMember]string{f0: "500", hung: "400", mai: "100"})
	p.requireShares(f0.tenant, "under-a", map[*pgMember]string{f0: "300", a: "420", hung: "280"})

	// An F1 again: his F2 comes back without a new word about her, but with neither the old rates nor the time between.
	hung.becomes("F1", f0, hour(-3))
	equal(t, "F2 under "+hung.id.String(), mai.place())
	equal(t, "", p.problem(f0.tenant, mai.id.String()))
	mai.trade("between", "1", hour(-4))
	mai.trade("again", "1", hour(-2))
	p.requireShares(f0.tenant, "between", map[*pgMember]string{f0: "1000"})
	p.requireShares(f0.tenant, "again", map[*pgMember]string{f0: "1000"})
	p.requireTree(f0.tenant)
	p.requireSplitsAddUp(f0.tenant)
}

// A new F0 and a demoted F1 in one report: until his demotion the F1 belonged to whoever was F0 then.
func TestPG_DemotionBeforeOrAfterANewF0(t *testing.T) {
	p := newPgEnv(t)
	at := time.Now().UTC().Truncate(time.Second).Add(-2 * time.Hour) // the F0 changes
	for name, demoted := range map[string]time.Time{"before": at.Add(-30 * time.Minute), "after": at.Add(30 * time.Minute)} {
		old, f1, f2 := p.branch()
		next := old.outsider()
		next.reported("F0", nil, at)
		f1.reported("F2", nil, demoted)
		p.sync(old.tenant)
		f2.trade("early", "1", at.Add(-40*time.Minute))
		f2.trade("middle", "1", at.Add(-10*time.Minute))
		f2.trade("new-f0", "1", at.Add(10*time.Minute))
		f2.trade("late", "1", at.Add(40*time.Minute))
		split := func(f0 *pgMember) map[*pgMember]string { return map[*pgMember]string{f0: "300", f1: "420", f2: "280"} }
		p.requireShares(old.tenant, "early", split(old))
		if name == "before" {
			p.requireShares(old.tenant, "middle", map[*pgMember]string{old: "1000"})
			p.requireShares(old.tenant, "new-f0", map[*pgMember]string{next: "1000"})
		} else {
			p.requireShares(old.tenant, "middle", split(old))
			p.requireShares(old.tenant, "new-f0", split(next))
		}
		p.requireShares(old.tenant, "late", map[*pgMember]string{next: "1000"})
		p.requireTree(old.tenant)
		equal(t, 0, p.count(`SELECT COUNT(*) FROM commission_agreements WHERE tenant_id = $1 AND effective_to IS NULL`, old.tenant), name)
	}
}

func TestPG_AgentBecomesTheF0(t *testing.T) {
	p := newPgEnv(t)
	old, a, f2 := p.branch()
	b := old.child("F1", time.Now().UTC().Add(-48*time.Hour))
	p.agree(old, b, "50", "10", time.Now().UTC().Add(-48*time.Hour))
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	a.becomes("F0", nil, at)
	equal(t, "F0, F2, F2, F1 under "+a.id.String(), a.place()+", "+old.place()+", "+f2.place()+", "+b.place())
	f2.trade("after", "1", at)
	f2.trade("before", "1", at.Add(-time.Second))
	b.trade("b", "1", at)
	p.requireShares(old.tenant, "after", map[*pgMember]string{a: "1000"})
	p.requireShares(old.tenant, "before", map[*pgMember]string{old: "300", a: "420", f2: "280"})
	p.requireShares(old.tenant, "b", map[*pgMember]string{a: "500", b: "500"})
	equal(t, 1, p.count(`SELECT COUNT(*) FROM commission_agreements WHERE tenant_id = $1 AND child_tenant_user_id IS NOT NULL AND effective_to IS NULL`, old.tenant))
	p.requireTree(old.tenant)
}

func TestPG_F0StaysUntilTheBrokerNamesAnother(t *testing.T) {
	p := newPgEnv(t)
	f0, f1, _ := p.branch()
	since := time.Now().UTC().Add(-time.Hour)
	f0.reported("F2", nil, since)
	p.sync(f0.tenant)
	equal(t, "F0 no_f0", f0.place()+" "+p.problem(f0.tenant, f0.id.String()))

	// Two clients named F0 in one statement: nobody can tell who it is.
	x, y := f0.outsider(), f0.outsider()
	x.reported("F0", nil, since)
	y.reported("F0", nil, since)
	p.exec(`UPDATE broker_clients SET tier_reported_at = $2 WHERE tenant_id = $1 AND tier = 'F0'`, f0.tenant, time.Now())
	p.sync(f0.tenant)
	p.sync(f0.tenant)
	equal(t, "F0 another_f0 another_f0", f0.place()+" "+p.problem(f0.tenant, x.id.String())+" "+p.problem(f0.tenant, y.id.String()))

	// The next statement repeats only y; every trade looks again.
	p.exec(`UPDATE broker_clients SET tier_reported_at = clock_timestamp() + INTERVAL '1 hour' WHERE tenant_id = $1 AND external_client_id = $2`, f0.tenant, y.id.String())
	f1.trade("t", "1", time.Now())
	equal(t, "F2, F2, F0", f0.place()+", "+x.place()+", "+y.place())
	equal(t, 0, p.count(`SELECT COUNT(*) FROM broker_clients WHERE tenant_id = $1 AND tier_pending`, f0.tenant))
	p.requireShares(f0.tenant, "t", map[*pgMember]string{y: "300", f1: "700"})

	// A claim older than the current F0's comes too late.
	x.reported("F0", nil, time.Now())
	p.sync(f0.tenant)
	equal(t, "F2, F0, ", x.place()+", "+y.place()+", "+p.problem(f0.tenant, x.id.String()))
	p.requireTree(f0.tenant)
}

func TestPG_LineWithoutTierChangesNothing(t *testing.T) {
	p := newPgEnv(t)
	f0, _, f2 := p.branch()
	p.exec(`INSERT INTO broker_clients (tenant_id, external_client_id, is_partner, reported_at) VALUES ($1, $2, TRUE, NOW()), ($1, 'unknown', TRUE, NOW())`, f0.tenant, f2.id.String())
	before := f2.place()
	p.sync(f0.tenant)
	f2.trade("t", "1", time.Now())
	equal(t, before, f2.place())
	equal(t, 3, p.count(`SELECT COUNT(*) FROM tenant_users WHERE tenant_id = $1`, f0.tenant))
	equal(t, 0, p.count(`SELECT COUNT(*) FROM tree_history WHERE tenant_id = $1`, f0.tenant))
	// A repeated position is no change either, whatever date it carries.
	f2.becomes("F2", p.clientMember(f0.tenant, strings.TrimPrefix(before, "F2 under ")), time.Now())
	equal(t, 0, p.count(`SELECT COUNT(*) FROM tree_history WHERE tenant_id = $1`, f0.tenant))
	equal(t, 0, p.notices(f2, "BRANCH_MOVED"))
}

func TestPG_SyncsTradesAndRatesTakeTurns(t *testing.T) {
	p := newPgEnv(t)
	for range 10 {
		f0, a, f2 := p.branch()
		p.exec(`UPDATE tenant_users SET tree_path = id::text WHERE id = $1`, f0.id)
		p.exec(`UPDATE tenant_users SET tree_path = $2 || '/' || id WHERE id = $1`, a.id, f0.id.String())
		p.exec(`UPDATE tenant_users SET tree_path = $2 || '/' || id WHERE id = $1`, f2.id, f0.id.String()+"/"+a.id.String())
		linked := time.Now().UTC().Add(-48 * time.Hour)
		b := f0.child("F1", linked)
		p.agree(f0, b, "50", "10", linked)
		next, since := f0.outsider(), time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
		next.reported("F0", nil, since)
		f2.reported("F2", b, since)
		p.report(f0.tenant, "joining", "F2", a.id.String(), since)
		account := p.clientAccount(f0.tenant, "joining")

		sync := func() int {
			if err := p.tree().Sync(context.Background(), f0.tenant); err != nil {
				t.Log(err)
				return 1
			}
			return 0
		}
		trade := func(ticket string, closed time.Time) func() int {
			return func() int {
				if err := p.deliver(f0.tenant, account, ticket, closed); err != nil {
					t.Log(err)
					return 1
				}
				return 0
			}
		}
		moved := func() int {
			code, body := f2.ingest("moved", "1000", "USD")
			if code != http.StatusOK {
				t.Log(body)
				return 1
			}
			return 0
		}
		rate := func() int {
			p.superPost("/agreements/r2", fmt.Sprintf(`{"tenant_id":%q,"f1_tenant_user_id":%q,"rate":"40"}`, a.tenant, a.id))
			return 0
		}
		codes := parallel(sync, sync, trade("new", since), trade("new", since), trade("old", since.Add(-time.Second)), moved, rate, sync)
		equal(t, len(codes), tally(codes, 0), codes)

		joining := p.clientMember(f0.tenant, "joining")
		p.requireShares(f0.tenant, "new", map[*pgMember]string{next: "300", a: "420", joining: "280"})
		p.requireShares(f0.tenant, "old", map[*pgMember]string{f0: "1000"})
		p.requireShares(f0.tenant, "moved", map[*pgMember]string{next: "500", b: "450", f2: "50"})
		p.requireTree(f0.tenant)
		p.requireSplitsAddUp(f0.tenant)
		equal(t, 1, p.notices(a, "MEMBER_LINKED"))
		equal(t, 1, p.count(`SELECT COUNT(*) FROM tree_history WHERE tenant_user_id = $1`, f2.id))
		equal(t, 1, p.partnerEvents(f0.tenant, "member.linked"))
		equal(t, next.id.String(), p.text(`SELECT string_agg(parent_tenant_user_id::text, ',') FROM commission_agreements WHERE child_tenant_user_id = $1 AND effective_to IS NULL`, a.id))
	}
}

func TestPG_TreeEventSyncsWithoutATrade(t *testing.T) {
	p := newPgEnv(t)
	tenant := p.tenant()
	p.report(tenant, "minh", "F0", "", time.Now())
	w := worker.NewTreeSyncWorker(nil, p.tree(), logger.NewNopLogger())
	for _, payload := range []string{`{`, `{"schema_version":1}`, fmt.Sprintf(`{"schema_version":1,"tenant_id":%q}`, tenant)} {
		if err := w.Handle(context.Background(), "k", []byte(payload)); err != nil {
			t.Fatal(payload, err)
		}
	}
	equal(t, "F0", p.clientMember(tenant, "minh").place())
}

// purge removes a tenant's members and tree: thousands of them would change the plans, and the speed, of every other test.
func (p *pgEnv) purge(tenant uuid.UUID) {
	p.t.Helper()
	tx, err := p.db.Begin(context.Background())
	if err != nil {
		p.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	// Checking every foreign key of every row would take minutes.
	if _, err := tx.Exec(context.Background(), `SET LOCAL session_replication_role = replica`); err != nil {
		p.t.Fatal(err)
	}
	for _, sql := range []string{
		`DELETE FROM outbox_messages WHERE position($1::uuid::text IN convert_from(payload, 'UTF8')) > 0`,
		`DELETE FROM broker_clients WHERE tenant_id = $1`,
		`DELETE FROM tree_history WHERE tenant_id = $1`,
		`DELETE FROM users u USING tenant_users tu WHERE tu.tenant_id = $1 AND u.id = tu.user_id`,
		`DELETE FROM tenant_users WHERE tenant_id = $1`,
	} {
		if _, err := tx.Exec(context.Background(), sql, tenant); err != nil {
			p.t.Fatal(err)
		}
	}
	if err := tx.Commit(context.Background()); err != nil {
		p.t.Fatal(err)
	}
}

func TestPG_TenThousandClientsAreFast(t *testing.T) {
	p := newPgEnv(t)
	tenant, since := p.tenant(), time.Now().UTC().Add(-time.Hour)
	defer p.purge(tenant)
	p.report(tenant, "f0", "F0", "", since)
	p.exec(`INSERT INTO broker_clients (tenant_id, external_client_id, display_name, reported_at, tier, parent_client_id, tier_since, tier_reported_at, tier_pending)
		SELECT $1, CASE WHEN i <= 100 THEN 'a' || i ELSE 'c' || i END, 'Client ' || i, NOW(), CASE WHEN i <= 100 THEN 'F1' ELSE 'F2' END,
		       CASE WHEN i <= 100 THEN 'f0' ELSE 'a' || (i % 100 + 1) END, $2, NOW(), TRUE
		FROM generate_series(1, 10000) i`, tenant, since)
	var took []time.Duration
	run := func() {
		started := time.Now()
		p.sync(tenant)
		took = append(took, time.Since(started).Round(time.Millisecond))
	}
	run()
	equal(t, 9900, p.count(`SELECT COUNT(*) FROM tenant_users WHERE tenant_id = $1 AND role = 'F2' AND parent_tenant_user_id IS NOT NULL`, tenant))
	p.requireTree(tenant)
	p.exec(`UPDATE broker_clients SET parent_client_id = 'a1', tier_since = NOW(), tier_pending = TRUE WHERE tenant_id = $1 AND tier = 'F2'`, tenant)
	run()
	p.report(tenant, "new-f0", "F0", "", time.Now())
	run()
	run() // nothing left to do
	p.requireTree(tenant)
	t.Log("first report, everybody moves, F0 replaced, nothing new:", took)
	if slices.Max(took) > 5*time.Second {
		t.Fatal("too slow", took)
	}
}
