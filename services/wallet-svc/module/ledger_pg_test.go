//go:build pgintegration

package module

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/worker"
)

func (m *pgMember) clawback(id, original, amount, currency string) (int, string) {
	return m.p.call(m.p.super, http.MethodPost, "/trades/clawback", fmt.Sprintf(
		`{"tenant_id":%q,"external_transaction_id":%q,"original_external_transaction_id":%q,"recall_amount":%q,"currency":%q}`, m.tenant, id, original, amount, currency))
}

func (m *pgMember) ingest(ticket, amount, currency string) (int, string) {
	body := ingestBody(m.tenant, m.id.String(), m.id, ticket)
	body = strings.Replace(body, `"rebate_amount":"1000"`, fmt.Sprintf(`"rebate_amount":%q`, amount), 1)
	return m.p.call(m.p.super, http.MethodPost, "/trades/ingest", strings.Replace(body, `"rebate_currency":"USD"`, fmt.Sprintf(`"rebate_currency":%q`, currency), 1))
}

// branch is an F0 (balance 1), an F1 at 70% and an F2 at 40%, all linked long ago.
func (p *pgEnv) branch() (f0, f1, f2 *pgMember) {
	p.t.Helper()
	linked := time.Now().UTC().Add(-48 * time.Hour)
	f0 = p.member("1")
	f1 = f0.child("F1", linked)
	f2 = f1.child("F2", linked)
	p.exec(`INSERT INTO commission_agreements (tenant_id, parent_tenant_user_id, child_tenant_user_id, rate, effective_from, created_by)
		VALUES ($1, $2, $3, 70, $4, $2), ($1, $3, NULL, 40, $4, $3)`, f0.tenant, f0.id, f1.id, linked)
	return f0, f1, f2
}

func (m *pgMember) balance() string {
	return m.p.text(`SELECT COALESCE((SELECT trim_scale(available_balance)::text FROM wallet_accounts WHERE tenant_user_id = $1), '0')`, m.id)
}

func (p *pgEnv) tradeWorker() *worker.TradeIngestionWorker {
	affiliate := service.NewAffiliateService(repository.NewTransactionManager(p.db), repository.NewTenantUserRepository(p.db),
		repository.NewAgreementRepository(p.db), repository.NewTransactionRepository(p.db), repository.NewCommissionRepository(p.db),
		repository.NewWalletRepository(p.db), repository.NewTradingAccountRepository(p.db))
	return worker.NewTradeIngestionWorker(nil, affiliate,
		service.NewIngestFailureService(repository.NewTransactionManager(p.db), repository.NewIngestFailureRepository(p.db), affiliate, nil), nil)
}

func TestPG_ParallelClawbacksNeverRecallMoreThanTheRebate(t *testing.T) {
	p := newPgEnv(t)
	for i := range 5 {
		f0, f1, f2 := p.branch()
		f2.trade("t", "1", yesterday())
		f0.settleAll("1000")
		var fns []func() int
		for n := range 6 {
			fns = append(fns, func() int {
				code, _ := f0.clawback(fmt.Sprint("cb", n), "t", "1000", "USD")
				return code
			}, func() int {
				code, _ := f0.withdraw("10", fmt.Sprint("w", i, n))
				return code
			})
		}
		codes := parallel(fns...)
		equal(t, 0, tally(codes, http.StatusInternalServerError), codes)
		equal(t, 1, p.count(`SELECT COUNT(*) FROM transactions WHERE tenant_id = $1 AND type = 'CLAWBACK'`, f0.tenant), codes)
		equal(t, "0/0", f1.balance()+"/"+f2.balance())
		equal(t, 0, p.count(`SELECT COUNT(*) FROM wallet_accounts a WHERE tenant_id = $1 AND available_balance + pending_balance <>
			(SELECT SUM(available_after - available_before + pending_after - pending_before) FROM wallet_ledgers WHERE wallet_account_id = a.id)`, f0.tenant))
		p.requireHeldInvariant(f0.tenant)
	}
}

func TestPG_ReusedIDsAreConflictsNotSuccesses(t *testing.T) {
	p := newPgEnv(t)
	f0, _, f2 := p.branch()
	for _, ticket := range []string{"t1", "t2"} {
		code, body := f2.ingest(ticket, "1000", "USD")
		equal(t, http.StatusOK, code, body)
	}
	code, body := f0.clawback("cb", "t1", "200", "USD")
	equal(t, http.StatusOK, code, body)

	for name, call := range map[string]func() (int, string){
		"clawback id is a ticket":     func() (int, string) { return f0.clawback("t1", "t1", "200", "USD") },
		"clawback of another trade":   func() (int, string) { return f0.clawback("cb", "t2", "200", "USD") },
		"clawback of another amount":  func() (int, string) { return f0.clawback("cb", "t1", "300", "USD") },
		"clawback of a clawback":      func() (int, string) { return f0.clawback("cb2", "cb", "1", "USD") },
		"ticket is a clawback id":     func() (int, string) { return f2.ingest("cb", "1000", "USD") },
		"ticket with another rebate":  func() (int, string) { return f2.ingest("t1", "999", "USD") },
		"ticket with another account": func() (int, string) { return f0.ingestOn(p.account(f0.tenant, &f0.id), "t1") },
	} {
		code, body := call()
		equal(t, http.StatusConflict, code, name, body)
	}
	for name, call := range map[string]func() (int, string){
		"same clawback": func() (int, string) { return f0.clawback("cb", "t1", "200", "USD") },
		"same trade":    func() (int, string) { return f2.ingest("t1", "1000", "USD") },
	} {
		code, body := call()
		equal(t, http.StatusOK, code, name, body)
	}

	w := p.tradeWorker()
	for _, cb := range []contracts.RebateClawback{
		{ClawbackID: "t2", OriginalTicket: "t1"}, {ClawbackID: "cb", OriginalTicket: "t2"}, {ClawbackID: strings.Repeat("x", 200), OriginalTicket: "t1"},
	} {
		cb.AccountNumber, cb.Amount, cb.Currency = "1", decimal.NewFromInt(200), "USD"
		raw, err := json.Marshal(contracts.RebateEvent{SchemaVersion: contracts.CurrentSchemaVersion, Type: contracts.RebateEventClawback, TenantID: f0.tenant, Clawback: &cb})
		if err != nil {
			t.Fatal(err)
		}
		if err := w.Handle(context.Background(), "k", raw); err != nil {
			t.Fatal(cb.ClawbackID, "must never block the queue:", err)
		}
	}
	equal(t, 1, p.count(`SELECT COUNT(*) FROM transactions WHERE tenant_id = $1 AND type = 'CLAWBACK'`, f0.tenant))
	equal(t, "1/540", f0.balance()+"/"+f0.held()) // 300 + 300 - 60
	equal(t, 3, p.count(`SELECT COUNT(*) FROM ingest_failures WHERE tenant_id = $1 AND kind = 'CLAWBACK' AND status = 'OPEN' AND char_length(ref) <= 120`, f0.tenant))
}

func (m *pgMember) ingestOn(account uuid.UUID, ticket string) (int, string) {
	return m.p.call(m.p.super, http.MethodPost, "/trades/ingest", ingestBody(m.tenant, m.id.String(), account, ticket))
}

func TestPG_ParallelDuplicateTradeIsAlreadyProcessed(t *testing.T) {
	p := newPgEnv(t)
	f0, _, f2 := p.branch()
	for _, ticket := range []string{"a", "b", "c", "d"} {
		codes := parallel(repeat(8, func() int {
			code, _ := f2.ingest(ticket, "1000", "USD")
			return code
		})...)
		equal(t, 8, tally(codes, http.StatusOK), codes)
	}
	codes := parallel(repeat(8, func() int {
		code, _ := f0.clawback("cb", "a", "100", "USD")
		return code
	})...)
	equal(t, 8, tally(codes, http.StatusOK), codes)
	equal(t, 5, p.count(`SELECT COUNT(*) FROM transactions WHERE tenant_id = $1`, f0.tenant))
	f0.requireBalances("1", "0")
	equal(t, "1170", f0.held()) // 4*300 - 30
}

func TestPG_OnlyBrokerCurrencies(t *testing.T) {
	p := newPgEnv(t)
	f0, _, f2 := p.branch()
	for _, currency := range []string{"", "EUR", "VND", "US"} {
		code, body := f2.ingest("bad", "500", currency)
		equal(t, http.StatusBadRequest, code, currency, body)
	}
	code, body := f2.ingest("cent", "500", " usc ")
	equal(t, http.StatusOK, code, body)
	equal(t, "USC 5.000000", p.text(`SELECT rebate_currency || ' ' || rebate_usd FROM transactions WHERE external_transaction_id = 'cent' AND tenant_id = $1`, f0.tenant))
	for _, currency := range []string{"USD", "EUR", ""} {
		code, body = f0.clawback("cb", "cent", "1", currency)
		equal(t, http.StatusBadRequest, code, currency, body)
	}
	code, body = f0.clawback("cb", "cent", "500", "usc")
	equal(t, http.StatusOK, code, body)
	f0.requireBalances("1", "0")
	equal(t, "0", f0.held())
}

func TestPG_ParallelLinksKeepTheFirstUpline(t *testing.T) {
	p := newPgEnv(t)
	f0, f1, _ := p.branch()
	other := f0.child("F1", time.Now().Add(-time.Hour))
	p.exec(`UPDATE tenant_users SET referral_code = 'FIRST' WHERE id = $1`, f1.id)
	p.exec(`UPDATE tenant_users SET referral_code = 'OTHER' WHERE id = $1`, other.id)
	for range 10 {
		m := f0.unlinked()
		link := func(code string) func() int {
			return func() int { status, _ := m.link(code); return status }
		}
		codes := parallel(link("FIRST"), link("OTHER"), link("FIRST"), link("OTHER"))
		equal(t, 1, tally(codes, http.StatusOK), codes)
		equal(t, 3, tally(codes, http.StatusBadRequest), codes)
	}

	// Nobody can pull a member of another tenant into a tree, and an operator links no one at all.
	victim := p.member("1")
	victim.role("F2")
	for admin, want := range map[uuid.UUID]int{p.super: http.StatusNotFound, p.admin("OPERATOR", f0.tenant): http.StatusForbidden} {
		code, body := p.call(admin, http.MethodPost, "/tree/link", fmt.Sprintf(`{"tenant_id":%q,"tenant_user_id":%q,"referral_code":"FIRST"}`, f0.tenant, victim.id))
		equal(t, want, code, body)
	}
	equal(t, 1, p.count(`SELECT COUNT(*) FROM tenant_users WHERE id = $1 AND parent_tenant_user_id IS NULL`, victim.id))
}

func (m *pgMember) role(role string) {
	m.p.t.Helper()
	m.p.exec(`UPDATE tenant_users SET role = $2 WHERE id = $1`, m.id, role)
}

// unlinked adds a member who signed in but entered no referral code.
func (m *pgMember) unlinked() *pgMember {
	m.p.t.Helper()
	c := &pgMember{p: m.p, tenant: m.tenant, id: uuid.New()}
	m.p.scan(&c.userID, `INSERT INTO users (email) VALUES ($1) RETURNING id`, c.id.String()+"@pg.test")
	m.p.exec(`INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role, tree_path) VALUES ($1::uuid, $2, $3, $1::uuid::text, 'F2', $1::uuid::text)`, c.id, c.tenant, c.userID)
	return c
}

func (m *pgMember) link(code string) (int, string) {
	return m.p.do(m.token(), http.MethodPost, "/tree/link", fmt.Sprintf(`{"tenant_id":%q,"tenant_user_id":%q,"referral_code":%q}`, m.tenant, m.id, code))
}

func TestPG_MembersNeverSeeTheirUpline(t *testing.T) {
	p := newPgEnv(t)
	f0, f1, f2 := p.branch()
	p.exec(`UPDATE tenant_users SET referral_code = 'JOIN' WHERE id = $1`, f1.id)
	joined := f0.unlinked()
	code, linked := joined.link("JOIN")
	equal(t, http.StatusOK, code, linked)
	_, me := p.do(f2.token(), http.MethodGet, "/tree/me", "")
	_, tree := p.do(f1.token(), http.MethodGet, "/tree/"+f1.path(), "")
	for name, body := range map[string]string{"link": linked, "me": me, "tree": tree} {
		if strings.Contains(body, "tree_path") || strings.Contains(body, f0.id.String()) {
			t.Fatal(name, "shows the upline:", body)
		}
	}
	for name, body := range map[string]string{"link": linked, "me": me} {
		if strings.Contains(body, f1.id.String()) {
			t.Fatal(name, "shows the upline:", body)
		}
	}
	contains(t, tree, `"parent_tenant_user_id":"`+f1.id.String())
	contains(t, tree, f2.id.String())
	_, tree = p.do(f0.token(), http.MethodGet, "/tree/"+f0.path(), "")
	contains(t, tree, `"parent_tenant_user_id":"`+f0.id.String())
	contains(t, tree, `"unlinked":[`)
	if strings.Contains(tree, "tree_path") {
		t.Fatal(tree)
	}
	_, tree = p.call(p.super, http.MethodGet, "/tree/"+f1.path(), "")
	contains(t, tree, `"tree_path":"`+f0.id.String())
}

func TestPG_TradeDetailSumsEveryRecallAndInventsNoRates(t *testing.T) {
	p := newPgEnv(t)
	f0, f1, f2 := p.branch()
	f2.trade("t", "1", time.Now())
	for i, amount := range []string{"100", "200", "300"} {
		code, body := f0.clawback(fmt.Sprint("cb", i), "t", amount, "USD")
		equal(t, http.StatusOK, code, body)
	}
	type detail struct {
		Data struct {
			Status         string
			SplitRates     map[string]string
			TraderRate     *string
			RebateClawback *string
			Clawback       *struct{ Amount, RatePercent, Reference string }
			Recipients     []struct{ Level, Clawback string }
		}
	}
	get := func(m *pgMember, ticket string) detail {
		t.Helper()
		code, body := p.do(m.token(), http.MethodGet, "/trades/"+ticket, "")
		equal(t, http.StatusOK, code, body)
		var d detail
		if err := json.Unmarshal([]byte(body), &d); err != nil {
			t.Fatal(err, body)
		}
		return d
	}
	d := get(f0, "t").Data
	equal(t, "partialClawback 600 60 cb2", fmt.Sprint(d.Status, " ", d.Clawback.Amount, " ", d.Clawback.RatePercent, " ", d.Clawback.Reference))
	equal(t, "[{F0 180} {F1 252} {F2 168}]", fmt.Sprint(d.Recipients))
	equal(t, "map[r1:70 r2:40]", fmt.Sprint(d.SplitRates))
	equal(t, "420", get(f1, "t").Data.Clawback.Amount)
	equal(t, "168", *get(f2, "t").Data.RebateClawback)
	code, body := f0.clawback("rest", "t", "400", "USD")
	equal(t, http.StatusOK, code, body)
	equal(t, "fullClawback", get(f0, "t").Data.Status)

	f0.ingestOn(p.account(f0.tenant, &f0.id), "own")
	equal(t, 0, len(get(f0, "own").Data.SplitRates), "no split happened")
	code, body = f1.ingest("f1-own", "1000", "USD")
	equal(t, http.StatusOK, code, body)
	equal(t, "map[r1:70]", fmt.Sprint(get(f0, "f1-own").Data.SplitRates))
	if rate := get(f1, "f1-own").Data.TraderRate; rate != nil {
		t.Fatal("invented trader rate", *rate)
	}
}

func TestPG_ErrorsNeverShowTheDatabase(t *testing.T) {
	p := newPgEnv(t)
	f0, _, f2 := p.branch()
	f0.adjust("100", "more")
	long := strings.Repeat("k", 200)
	calls := map[string]func() (int, string){
		"idempotency key": func() (int, string) { return f0.withdraw("10", long) },
		"ticket":          func() (int, string) { return f2.ingest(long, "1", "USD") },
		"rebate":          func() (int, string) { return f2.ingest("big", "1"+strings.Repeat("0", 30), "USD") },
		"clawback id":     func() (int, string) { return f0.clawback(long, "t", "1", "USD") },
		"unknown trade":   func() (int, string) { return f0.clawback("cb", "nope", "1", "USD") },
		"referral code":   func() (int, string) { return f2.link(long) },
		"nul byte": func() (int, string) {
			return p.do(f0.unlinked().token(), http.MethodGet, "/trades/%00", "")
		},
		"unknown user": func() (int, string) {
			return p.call(p.super, http.MethodPost, "/tree/register-trader", fmt.Sprintf(`{"tenant_id":%q,"user_id":2000000000,"external_uuid":"x"}`, f0.tenant))
		},
		"long external uuid": func() (int, string) {
			return p.call(p.super, http.MethodPost, "/tree/register-trader", fmt.Sprintf(`{"tenant_id":%q,"user_id":%d,"external_uuid":%q}`, f0.tenant, f0.userID, long+long))
		},
	}
	for name, call := range calls {
		code, body := call()
		if code < 400 || code >= 500 {
			t.Error(name, code, body)
		}
		for _, leak := range []string{"SQLSTATE", "ERROR:", "varying", "constraint", "numeric field", "no rows"} {
			if strings.Contains(body, leak) {
				t.Error(name, "leaks a database error:", body)
			}
		}
	}
}

func TestPG_LedgerTimeFollowsTheWalletLock(t *testing.T) {
	p := newPgEnv(t)
	m := p.member("1000")
	var ids []string
	for i := range 8 {
		ids = append(ids, m.mustWithdraw("10", fmt.Sprint("w", i), "PENDING"))
	}
	p.exec(`UPDATE withdrawals SET status = 'NEEDS_REVIEW' WHERE tenant_id = $1`, m.tenant)
	var fns []func() int
	for i, id := range ids {
		fns = append(fns, func() int {
			return p.superPost("/withdrawals/"+id+"/confirm", fmt.Sprintf(`{"block_number":1,"tx_hash":"0x%064d"}`, i+1))
		}, func() int {
			code, _ := m.adjust("1", fmt.Sprint("race", i))
			return code
		})
	}
	// Hold the wallet lock so that every request waits for it with whatever time it has already read.
	tx, err := p.db.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(context.Background(), `SELECT 1 FROM wallet_accounts WHERE id = $1 FOR UPDATE`, m.wallet); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(300*time.Millisecond, func() { _ = tx.Commit(context.Background()) })
	codes := parallel(fns...)
	equal(t, len(codes), tally(codes, http.StatusOK), codes)
	m.requireBalances("928", "0")
}
