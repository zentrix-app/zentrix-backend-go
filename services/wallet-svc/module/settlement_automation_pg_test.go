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
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

// fakeChain holds the transfers to one treasury, one block each.
type fakeChain struct {
	mu       sync.Mutex
	treasury string
	head     int64
	list     []contracts.Deposit
	down     bool
}

func hexID(n int) string {
	return "0x" + (strings.ReplaceAll(uuid.NewString()+uuid.NewString(), "-", ""))[:n]
}

func newFakeChain() *fakeChain { return &fakeChain{treasury: hexID(40), head: 100} }

func (f *fakeChain) Account() contracts.DepositAccount {
	return contracts.DepositAccount{ChainID: 97, Token: "0xt", Treasury: f.treasury}
}

func (f *fakeChain) Scan(_ context.Context, after int64) (contracts.DepositScan, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return contracts.DepositScan{}, errors.New("node down")
	}
	if after == 0 {
		return contracts.DepositScan{To: f.head}, nil
	}
	// Like the real scanner, blocks are read again; one block per scan exercises catching up.
	to := min(after+1, f.head)
	return contracts.DepositScan{To: to, More: to < f.head, Deposits: slices.DeleteFunc(slices.Clone(f.list), func(d contracts.Deposit) bool { return d.Block > to })}, nil
}

// send confirms one transfer and returns its hash.
func (f *fakeChain) send(from, amount string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.head++
	d := contracts.Deposit{TxHash: hexID(64), LogIndex: 3, Block: f.head, At: time.Now().UTC().Add(-time.Minute), From: from, Amount: decimal.RequireFromString(amount)}
	f.list = append(f.list, d)
	return d.TxHash
}

func (p *pgEnv) statements(_ context.Context, tenant uuid.UUID, days []string) (out []string, err error) {
	for _, d := range p.differing[tenant] {
		if slices.Contains(days, d) {
			out = append(out, d)
		}
	}
	return out, nil
}

func (p *pgEnv) automation() *service.SettlementAutomation {
	audit := func(ctx context.Context, e adminaccess.Entry) error { return adminaccess.Record(ctx, p.db, e) }
	return service.NewSettlementAutomation(service.NewSettlementService(repository.NewTransactionManager(p.db), repository.NewSettlementRepository(p.db),
		service.NewNotifier(database.NewOutboxRepository(p.db)), audit, p.statements), p.chain)
}

func (p *pgEnv) settle() {
	p.t.Helper()
	if err := p.automation().RunOnce(context.Background()); err != nil {
		p.t.Fatal(err)
	}
}

func (p *pgEnv) ok(method, path, body string) string {
	p.t.Helper()
	code, res := p.call(p.super, method, path, body)
	if code != http.StatusOK && code != http.StatusCreated {
		p.t.Fatalf("%s %s = %d %s", method, path, code, res)
	}
	return res
}

func (m *pgMember) mode(mode string) {
	m.p.t.Helper()
	m.p.ok(http.MethodPut, "/settlement-rules/"+m.tenant.String(), fmt.Sprintf(`{"mode":%q}`, mode))
}

// pays registers a sending wallet for the broker.
func (m *pgMember) pays() string {
	m.p.t.Helper()
	address := hexID(40)
	m.p.ok(http.MethodPost, "/broker-wallets", fmt.Sprintf(`{"tenant_id":%q,"address":%q,"label":"main"}`, m.tenant, "0x"+strings.ToUpper(address[2:])))
	return address
}

// newPgBroker is an active broker with a tree, a wallet and a chain that was already read once.
func (p *pgEnv) broker(mode string) (all []*pgMember, wallet string) {
	p.t.Helper()
	f0, f1, f2 := p.branch()
	p.exec(`UPDATE tenants SET status = 'ACTIVE' WHERE id = $1`, f0.tenant)
	wallet = f0.pays()
	if mode != "MANUAL" {
		f0.mode(mode)
	}
	p.settle()
	return []*pgMember{f0, f1, f2}, wallet
}

// books lists the broker's settlements as "source status expected paid carried", oldest first, and checks the money rules.
func (m *pgMember) books() string {
	m.p.t.Helper()
	m.p.requireHeldInvariant(m.tenant)
	equal(m.p.t, 0, m.p.count(`SELECT COUNT(*) FROM broker_deposits d WHERE d.tenant_id = $1 AND d.amount_usd - d.remaining_usd <>
		(SELECT COALESCE(SUM(amount_usd), 0) FROM broker_settlement_payments WHERE deposit_id = d.id)`, m.tenant), "used money is not what was booked")
	equal(m.p.t, 0, m.p.count(`SELECT COUNT(*) FROM broker_settlements s WHERE s.tenant_id = $1 AND s.status = 'RELEASED' AND
		(s.settled_usd <> (SELECT SUM(rebate_usd) FROM transactions WHERE settlement_id = s.id)
		 OR s.settled_usd > s.carried_usd + (SELECT COALESCE(SUM(amount_usd), 0) FROM broker_settlement_payments WHERE settlement_id = s.id))`, m.tenant), "released without the money")
	return m.p.text(`SELECT COALESCE(string_agg(concat_ws(' ', s.source, s.status, trim_scale(x.expected), trim_scale(x.paid), trim_scale(s.carried_usd)), ', ' ORDER BY s.created_at, s.id), '')
		FROM broker_settlements s CROSS JOIN LATERAL (SELECT (SELECT COALESCE(SUM(rebate_usd), 0) FROM transactions WHERE settlement_id = s.id) AS expected,
			(SELECT COALESCE(SUM(amount_usd), 0) FROM broker_settlement_payments WHERE settlement_id = s.id) AS paid) x
		WHERE s.tenant_id = $1`, m.tenant)
}

func (m *pgMember) waiting() string {
	return m.p.text(`SELECT trim_scale(COALESCE(SUM(remaining_usd), 0))::text FROM broker_deposits WHERE tenant_id = $1`, m.tenant)
}

// later lets the pause between two realtime settlements pass.
func (m *pgMember) later() {
	m.p.exec(`UPDATE broker_settlements SET created_at = created_at - INTERVAL '10 minutes' WHERE tenant_id = $1`, m.tenant)
}

func ago(d time.Duration) time.Time { return time.Now().UTC().Add(-d) }

func TestPG_RealtimeReleasesWhatTheMoneyCovers(t *testing.T) {
	p := newPgEnv(t)
	all, wallet := p.broker("REALTIME")
	f0, f2 := all[0], all[2]
	for i, d := range []time.Duration{3 * time.Hour, 2 * time.Hour, time.Hour} {
		f2.trade(fmt.Sprint("t", i), "1", ago(d))
	}
	p.settle()
	f0.requireMoney("nothing paid", all, "1/900", "0/1260", "0/840")
	equal(t, "", f0.books())

	// 2500 covers the two oldest trades; the rest of the money waits for the third.
	p.chain.send(wallet, "2500")
	p.settle()
	f0.requireMoney("two covered", all, "601/300", "840/420", "560/280")
	equal(t, "REALTIME RELEASED 2000 2000 0", f0.books())
	equal(t, "500", f0.waiting())
	p.settle()
	p.settle()
	equal(t, "REALTIME RELEASED 2000 2000 0", f0.books(), "nothing may happen twice")

	p.chain.send(wallet, "499.999999")
	p.settle()
	equal(t, "REALTIME RELEASED 2000 2000 0", f0.books(), "one micro short")
	p.chain.send(wallet, "0.000001")
	p.settle()
	f0.requireMoney("all covered", all, "901/0", "1260/0", "840/0")
	equal(t, "REALTIME RELEASED 2000 2000 0, REALTIME RELEASED 1000 1000 0", f0.books())
	equal(t, 1, f2.noticeCount(contracts.NoticeCommissionReleased), "one message a day")
	equal(t, 2, p.partnerEvents(f0.tenant, "commission.settled"))

	// A prepaid broker: trades are released without another transfer, in batches.
	p.chain.send(wallet, "5000")
	p.settle()
	equal(t, "5000", f0.waiting())
	f2.trade("p1", "1", ago(30*time.Minute))
	p.settle()
	equal(t, "4000", f0.waiting())
	f2.trade("p2", "1", ago(20*time.Minute))
	p.settle()
	equal(t, "4000", f0.waiting(), "the pause between two settlements")
	f2.trade("p3", "1", ago(10*time.Minute))
	f0.later()
	p.settle()
	equal(t, "2000", f0.waiting(), "both trades in one settlement")

	// A recall of released money is netted against the next trade.
	code, body := f0.clawback("cb", "p3", "400", "USD")
	equal(t, http.StatusOK, code, body)
	f0.later()
	p.settle()
	equal(t, "2000", f0.waiting(), "a debt of ours alone settles nothing")
	f2.trade("p4", "1", ago(time.Minute))
	p.settle()
	equal(t, "1400", f0.waiting())
	f0.requireMoney("end", all, "1981/0", "2772/0", "1848/0")

	// A suspended broker is left alone.
	p.exec(`UPDATE tenants SET status = 'SUSPENDED' WHERE id = $1`, f0.tenant)
	f2.trade("p5", "1", ago(time.Minute))
	f0.later()
	p.settle()
	equal(t, "1400", f0.waiting())
}

func TestPG_RealtimeAcrossServersPaysOnce(t *testing.T) {
	p := newPgEnv(t)
	for i := range 5 {
		all, wallet := p.broker("REALTIME")
		f0, f2 := all[0], all[2]
		for n := range 4 {
			f2.trade(fmt.Sprint("t", n), "1", ago(time.Duration(n+1)*time.Hour))
		}
		p.chain.send(wallet, "1500")
		p.chain.send(wallet, "1700")
		run := func() int {
			if err := p.automation().RunOnce(context.Background()); err != nil {
				t.Error(err)
				return 500
			}
			return 200
		}
		claw := func() int { code, _ := f0.clawback("cb", "t3", "300", "USD"); return code }
		codes := parallel(run, run, claw, run, run)
		equal(t, 5, tally(codes, http.StatusOK), i, codes)
		f0.books()
		f0.later()
		p.settle()
		// 3200 covers three trades whether the recall came before their release (2700 settled) or after it (3000, then taken
		// back from the available balances); the newest trade waits either way.
		equal(t, "3200", p.text(`SELECT trim_scale((SELECT SUM(settled_usd) FROM broker_settlements WHERE tenant_id = $1)
			+ (SELECT SUM(remaining_usd) FROM broker_deposits WHERE tenant_id = $1))::text`, f0.tenant), i, f0.books())
		equal(t, 2, p.count(`SELECT COUNT(*) FROM broker_deposits WHERE tenant_id = $1`, f0.tenant))
		f0.requireMoney("raced", all, "811/300", "1134/420", "756/280")
	}
}

func TestPG_ScheduledSettlementIsPaidFromTheChain(t *testing.T) {
	p := newPgEnv(t)
	all, wallet := p.broker("MANUAL")
	f0, f2 := all[0], all[2]
	f2.trade("old", "1", ago(40*time.Hour))
	f2.trade("today", "1", time.Now().UTC())
	f0.mode("DAILY")
	p.settle()
	equal(t, "SCHEDULE OPEN 1000 0 0", f0.books())
	p.chain.send(wallet, "400")
	p.settle()
	p.chain.send(wallet, "700.5")
	p.settle()
	equal(t, "SCHEDULE OPEN 1000 1000 0", f0.books(), "a schedule never releases by itself")
	equal(t, "100.5", f0.waiting())
	f0.requireMoney("paid, not approved", all, "1/600", "0/840", "0/560")

	id := p.text(`SELECT id::text FROM broker_settlements WHERE tenant_id = $1`, f0.tenant)
	payment := p.text(`SELECT id::text FROM broker_settlement_payments WHERE settlement_id = $1::uuid LIMIT 1`, id)
	code, body := p.call(p.super, http.MethodDelete, "/settlements/"+id+"/payments/"+payment, "")
	equal(t, "409 payment_from_chain", codeOf(t, code, body))
	body = p.ok(http.MethodPost, "/settlements/"+id+"/release", "")
	contains(t, body, `"source":"SCHEDULE"`)
	contains(t, body, `"deposit_id":"`)
	f0.requireMoney("approved", all, "301/300", "420/420", "280/280")

	// A late trade of a handled period waits for the next one; the same period is never settled twice.
	f2.trade("late", "1", ago(40*time.Hour))
	p.settle()
	equal(t, "SCHEDULE RELEASED 1000 1000 0", f0.books())
	p.exec(`UPDATE settlement_rules SET last_cutoff = last_cutoff - INTERVAL '1 day' WHERE tenant_id = $1`, f0.tenant)
	p.settle()
	equal(t, "SCHEDULE RELEASED 1000 1000 0, SCHEDULE OPEN 1000 100.5 0", f0.books(), "left over money goes first")

	// Nobody owes anything: the period is done without an empty settlement.
	idle, _ := p.broker("WEEKLY")
	equal(t, "", idle[0].books())
	equal(t, 1, p.count(`SELECT COUNT(*) FROM settlement_rules WHERE tenant_id = $1 AND last_cutoff IS NOT NULL`, idle[0].tenant))
}

func TestPG_TypedAndReadPaymentsCountOnce(t *testing.T) {
	p := newPgEnv(t)
	all, wallet := p.broker("MANUAL")
	f0, f2 := all[0], all[2]
	f2.trade("t", "1", yesterday())
	s := f0.settlement()
	hash := p.chain.send(wallet, "800")
	// Typed in from a block explorer, in capitals and with a space, before the server read it.
	code, body := p.pay(s.ID, "800", " 0X"+strings.ToUpper(hash[2:30])+" "+strings.ToUpper(hash[30:]))
	equal(t, http.StatusOK, code, body)
	p.settle()
	equal(t, "MANUAL OPEN 1000 800 0", f0.books())
	equal(t, "0", f0.waiting())

	second := p.chain.send(wallet, "50")
	p.settle()
	equal(t, "MANUAL OPEN 1000 850 0", f0.books())
	code, body = p.pay(s.ID, "50", second)
	equal(t, "409 duplicate_reference", codeOf(t, code, body))
	stray := p.chain.send(hexID(40), "150")
	p.settle()
	code, body = p.pay(s.ID, "150", stray)
	equal(t, "409 payment_from_chain", codeOf(t, code, body), "register the sender instead")
	code, body = p.pay(s.ID, "150", "bank")
	equal(t, http.StatusOK, code, body)

	// Money an admin typed in needs the admin's approval, whatever the rule.
	f0.mode("REALTIME")
	p.settle()
	equal(t, "MANUAL OPEN 1000 1000 0", f0.books())
	p.ok(http.MethodPost, "/settlements/"+s.ID+"/release", "{}")
	f0.requireMoney("released", all, "301/0", "420/0", "280/0")
}

func TestPG_UnknownSenders(t *testing.T) {
	p := newPgEnv(t)
	all, _ := p.broker("REALTIME")
	f0, f2 := all[0], all[2]
	f2.trade("t", "1", ago(time.Hour))
	sender := hexID(40)
	hash := p.chain.send(sender, "1000")
	dust := p.chain.send(hexID(40), "0.99")
	p.settle()
	equal(t, "", f0.books(), "an unknown sender pays for nobody")
	equal(t, 0, p.count(`SELECT COUNT(*) FROM broker_deposits WHERE tx_hash = $1`, dust))
	id := p.text(`SELECT id::text FROM broker_deposits WHERE tx_hash = $1`, hash)

	code, body := p.call(p.super, http.MethodPost, "/deposits/"+id+"/ignore", `{"reason":" "}`)
	equal(t, "400 invalid_note", codeOf(t, code, body))
	p.ok(http.MethodPost, "/deposits/"+id+"/ignore", `{"reason":"our top-up"}`)
	code, body = p.call(p.super, http.MethodPost, "/deposits/"+id+"/ignore", `{"reason":"again"}`)
	equal(t, "409 deposit_state_conflict", codeOf(t, code, body))
	wallet := fmt.Sprintf(`{"tenant_id":%q,"address":%q}`, f0.tenant, sender)
	var added struct{ Data struct{ ID string } }
	if err := json.Unmarshal([]byte(p.ok(http.MethodPost, "/broker-wallets", wallet)), &added); err != nil {
		t.Fatal(err)
	}
	p.settle()
	equal(t, "", f0.books(), "ignored money stays out")
	p.ok(http.MethodPost, "/deposits/"+id+"/restore", "")
	p.settle()
	equal(t, "REALTIME RELEASED 1000 1000 0", f0.books(), "registering the sender claims what it sent before")
	code, body = p.call(p.super, http.MethodPost, "/deposits/"+id+"/ignore", `{"reason":"too late"}`)
	equal(t, "409 deposit_state_conflict", codeOf(t, code, body))

	other := p.member("1")
	p.ok(http.MethodDelete, "/broker-wallets/"+added.Data.ID, "")
	p.chain.send(sender, "70")
	p.settle()
	equal(t, "0", f0.waiting(), "a removed wallet is unknown again")
	p.ok(http.MethodPost, "/broker-wallets", strings.Replace(wallet, f0.tenant.String(), other.tenant.String(), 1))
	p.settle()
	equal(t, "70", other.waiting())

	for want, call := range map[string][3]string{
		"409 broker_wallet_taken":     {http.MethodPost, "/broker-wallets", wallet},
		"400 invalid_broker_wallet":   {http.MethodPost, "/broker-wallets", fmt.Sprintf(`{"tenant_id":%q,"address":%q}`, f0.tenant, p.chain.treasury)},
		"404 tenant_not_found":        {http.MethodPost, "/broker-wallets", fmt.Sprintf(`{"tenant_id":%q,"address":%q}`, uuid.New(), hexID(40))},
		"404 broker_wallet_not_found": {http.MethodDelete, "/broker-wallets/" + uuid.NewString(), ""},
		"404 deposit_not_found":       {http.MethodPost, "/deposits/" + uuid.NewString() + "/restore", ""},
		"400 invalid_settlement_mode": {http.MethodPut, "/settlement-rules/" + f0.tenant.String(), `{"mode":"HOURLY"}`},
	} {
		code, body := p.call(p.super, call[0], call[1], call[2])
		equal(t, want, codeOf(t, code, body))
	}
	code, body = p.call(p.super, http.MethodPut, "/settlement-rules/"+uuid.NewString(), `{"mode":"DAILY"}`)
	equal(t, "404 tenant_not_found", codeOf(t, code, body))
	op := p.admin("OPERATOR", f0.tenant)
	for _, r := range [][2]string{{http.MethodPut, "/settlement-rules/" + f0.tenant.String()}, {http.MethodPost, "/broker-wallets"},
		{http.MethodDelete, "/broker-wallets/" + uuid.NewString()}, {http.MethodPost, "/deposits/" + id + "/ignore"}, {http.MethodPost, "/deposits/" + id + "/restore"}} {
		code, body := p.call(op, r[0], r[1], "{}")
		equal(t, http.StatusForbidden, code, r, body)
	}
	equal(t, 1, p.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE tenant_id = $1 AND action = 'settlement.rule_update'`, f0.tenant))
}

func TestPG_StatementMismatchStopsTheRelease(t *testing.T) {
	p := newPgEnv(t)
	all, wallet := p.broker("REALTIME")
	f0, f2 := all[0], all[2]
	bad := ago(40 * time.Hour)
	day := bad.Format(time.DateOnly)
	p.differing[f0.tenant] = []string{day}
	f2.trade("bad", "1", bad)
	f2.trade("good", "1", ago(time.Minute))
	p.chain.send(wallet, "2000")
	p.settle()
	equal(t, "", f0.books())
	blocked := func() string {
		return p.text(`SELECT COALESCE(blocked_date::text, '') FROM settlement_rules WHERE tenant_id = $1`, f0.tenant)
	}
	equal(t, day, blocked())
	equal(t, "2000", f0.waiting(), "the money is kept")

	s := f0.settlement()
	p.settle()
	equal(t, "MANUAL OPEN 1000 1000 0", f0.books())
	code, body := p.release(s.ID)
	equal(t, "409 statement_mismatch", codeOf(t, code, body))
	contains(t, body, day)
	p.ok(http.MethodPost, "/settlements/"+s.ID+"/release", `{"override_reason":"confirmed by the broker"}`)
	equal(t, 1, p.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE target_id = $1 AND action = 'settlement.release'
		AND new_value->>'override_reason' = 'confirmed by the broker' AND new_value->'differing_statements'->>0 = $2`, s.ID, day))
	p.settle()
	equal(t, "MANUAL RELEASED 1000 1000 0, REALTIME RELEASED 1000 1000 0", f0.books(), "the rest goes on by itself")
	equal(t, "", blocked())
}

func TestPG_ChainDownDoesNotStopSettlements(t *testing.T) {
	p := newPgEnv(t)
	all, wallet := p.broker("REALTIME")
	p.chain.send(wallet, "1000")
	p.settle()
	p.chain.down = true
	all[2].trade("t", "1", ago(time.Minute))
	if err := p.automation().RunOnce(context.Background()); err == nil {
		t.Error("an unreadable chain is not reported")
	}
	equal(t, "REALTIME RELEASED 1000 1000 0", all[0].books())

	p.chain.down = false
	for range 50 { // more blocks than one run reads
		p.chain.send(wallet, "1")
	}
	for range 3 {
		p.settle()
	}
	equal(t, "50", all[0].waiting())
}
