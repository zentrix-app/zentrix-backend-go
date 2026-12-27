//go:build pgintegration

package module

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

func (p *pgEnv) payoutWalletOptions() []service.PayoutWalletOption {
	return []service.PayoutWalletOption{
		service.WithPayoutWalletCooldown(24 * time.Hour),
		service.WithAddressScreen(func(ctx context.Context, address string) (bool, error) {
			if p.screen == nil {
				return false, nil
			}
			return p.screen(ctx, address)
		}),
	}
}

func (p *pgEnv) agree(f0, f1 *pgMember, r1, r2 string, from time.Time) {
	p.t.Helper()
	p.exec(`INSERT INTO commission_agreements (tenant_id, parent_tenant_user_id, child_tenant_user_id, rate, effective_from, created_by)
		VALUES ($1, $2, $3, $4::numeric, $6, $2), ($1, $3, NULL, $5::numeric, $6, $3)`, f0.tenant, f0.id, f1.id, r1, r2, from)
}

// outsider is what the first SSO login leaves: an unlinked F2 with a trading account.
func (m *pgMember) outsider() *pgMember {
	m.p.t.Helper()
	c := m.child("F2", time.Now())
	m.p.exec(`UPDATE tenant_users SET parent_tenant_user_id = NULL, linked_at = NULL, tree_path = id::text WHERE id = $1`, c.id)
	return c
}

func (p *pgEnv) unownedTrade(tenant, account uuid.UUID, ticket string, closed time.Time) {
	p.t.Helper()
	code, body := p.call(p.super, http.MethodPost, "/trades/ingest", fmt.Sprintf(
		`{"tenant_id":%q,"trading_account_id":%q,"external_transaction_id":%q,"symbol":"XAUUSD","lots":"1","close_time":%q,"rebate_amount":"1000","rebate_currency":"USD"}`,
		tenant, account, ticket, closed.Format(time.RFC3339)))
	equal(p.t, http.StatusOK, code, body)
}

// requireShares checks who was paid what for a ticket.
func (p *pgEnv) requireShares(tenant uuid.UUID, ticket string, want map[*pgMember]string) {
	p.t.Helper()
	rows, err := p.db.Query(context.Background(), `
		SELECT ct.beneficiary_tenant_user_id, trim_scale(ct.commission_amount)::text
		FROM commission_transactions ct JOIN transactions t ON t.id = ct.transaction_id
		WHERE t.tenant_id = $1 AND t.external_transaction_id = $2`, tenant, ticket)
	if err != nil {
		p.t.Fatal(err)
	}
	defer rows.Close()
	got := map[uuid.UUID]string{}
	for rows.Next() {
		var id uuid.UUID
		var amount string
		if err := rows.Scan(&id, &amount); err != nil {
			p.t.Fatal(err)
		}
		got[id] = amount
	}
	if len(got) != len(want) {
		p.t.Fatalf("%s paid %v, want %d shares", ticket, got, len(want))
	}
	for m, amount := range want {
		if got[m.id] != amount {
			p.t.Fatalf("%s paid %v, want %s for %s", ticket, got, amount, m.id)
		}
	}
}

// requireTree proves that every path spells out the parents of its member.
func (p *pgEnv) requireTree(tenant uuid.UUID) {
	p.t.Helper()
	equal(p.t, 0, p.count(`
		SELECT COUNT(*) FROM tenant_users c JOIN tenant_users p ON p.id = c.parent_tenant_user_id
		WHERE c.tenant_id = $1 AND (c.tree_path <> p.tree_path || '/' || c.id OR (p.role, c.role) NOT IN (('F0', 'F1'), ('F1', 'F2')))`, tenant), "tree path")
	equal(p.t, 0, p.count(`
		SELECT COUNT(*) FROM tree_history a JOIN tree_history b ON b.tenant_user_id = a.tenant_user_id AND b.id <> a.id
		WHERE a.tenant_id = $1 AND a.effective_from < b.effective_to AND b.effective_from < a.effective_to`, tenant), "overlapping history")
}

func (p *pgEnv) notices(m *pgMember, kind string) int {
	p.t.Helper()
	return p.count(`SELECT COUNT(*) FROM outbox_messages WHERE service = 'wallet-svc-notices' AND convert_from(payload, 'UTF8')::jsonb->'data'->>'tenant_user_id' = $1 AND convert_from(payload, 'UTF8')::jsonb->'data'->>'kind' = $2`,
		m.id.String(), kind)
}

func moveBody(from, to *pgMember) string {
	return fmt.Sprintf(`{"tenant_id":%q,"from_f1_id":%q,"to_f1_id":%q,"reason":"left"}`, from.tenant, from.id, to.id)
}

func replaceBody(m *pgMember, code string) string {
	return fmt.Sprintf(`{"tenant_id":%q,"new_user_id":%d,"referral_code":%q,"reason":"contract ended"}`, m.tenant, m.userID, code)
}

func TestPG_MoveBranchSplitsByTheTreeAtCloseTime(t *testing.T) {
	p := newPgEnv(t)
	f0, a, f2 := p.branch() // 70 / 40
	p.exec(`UPDATE tenant_users SET tree_path = id::text WHERE id = $1`, f0.id)
	linked := time.Now().UTC().Add(-48 * time.Hour)
	b := f0.child("F1", linked)
	p.agree(f0, b, "50", "10", linked)
	before := time.Now().UTC().Add(-time.Hour)

	op := p.admin("OPERATOR", f0.tenant)
	code, _ := p.call(op, http.MethodPost, "/tree/move-branch", moveBody(a, b))
	equal(t, http.StatusForbidden, code)
	for name, body := range map[string]string{
		"same F1": moveBody(a, a), "an F2": moveBody(a, f2), "the F0": moveBody(f0, b), "another tenant": moveBody(a, p.member("1").child("F1", linked)),
	} {
		equal(t, http.StatusUnprocessableEntity, p.superPost("/tree/move-branch", body), name)
	}
	equal(t, http.StatusBadRequest, p.superPost("/tree/move-branch", strings.Replace(moveBody(a, b), "left", " ", 1)))

	code, body := p.call(p.super, http.MethodPost, "/tree/move-branch", moveBody(a, b))
	equal(t, http.StatusOK, code, body)
	contains(t, body, `"moved":1`)
	p.requireTree(f0.tenant)
	equal(t, 1, p.notices(f2, "BRANCH_MOVED"))
	equal(t, 1, p.notices(b, "BRANCH_MOVED"))
	equal(t, 1, p.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE tenant_id = $1 AND action = 'tree.move_branch'`, f0.tenant))

	// The old branch's rates change after the move: the late trade still uses the ones at its close time.
	equal(t, http.StatusOK, p.superPost("/agreements/r2", fmt.Sprintf(`{"tenant_id":%q,"f1_tenant_user_id":%q,"rate":"90"}`, a.tenant, a.id)))
	f2.trade("before-link", "1", linked.Add(-time.Hour))
	f2.trade("before-move", "1", before)
	f2.trade("after-move", "1", time.Now().Add(2*time.Second))
	p.requireShares(f0.tenant, "before-link", map[*pgMember]string{f0: "1000"})
	p.requireShares(f0.tenant, "before-move", map[*pgMember]string{f0: "300", a: "420", f2: "280"})
	p.requireShares(f0.tenant, "after-move", map[*pgMember]string{f0: "500", b: "450", f2: "50"})

	time.Sleep(1100 * time.Millisecond) // two moves in one second leave no stay in between
	// Moving back must not make the first stay look like the second one.
	equal(t, http.StatusOK, p.superPost("/tree/move-branch", moveBody(b, a)))
	p.requireTree(f0.tenant)
	equal(t, 2, p.count(`SELECT COUNT(*) FROM tree_history WHERE tenant_user_id = $1`, f2.id))
	between := p.text(`SELECT to_char(effective_from AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"') FROM tree_history WHERE tenant_user_id = $1 ORDER BY effective_from DESC LIMIT 1`, f2.id)
	at, err := time.Parse(time.RFC3339Nano, between)
	if err != nil {
		t.Fatal(err)
	}
	f2.trade("before-both", "1", before.Add(time.Minute))
	code, body = p.call(p.super, http.MethodPost, "/trades/ingest", fmt.Sprintf(
		`{"tenant_id":%q,"tenant_user_id":%q,"trading_account_id":%q,"external_transaction_id":"between","symbol":"XAUUSD","lots":"1","close_time":%q,"rebate_amount":"1000","rebate_currency":"USD"}`,
		f2.tenant, f2.id, f2.id, at.Format(time.RFC3339Nano)))
	equal(t, http.StatusOK, code, body)
	p.requireShares(f0.tenant, "between", map[*pgMember]string{f0: "500", b: "450", f2: "50"})
	p.requireShares(f0.tenant, "before-both", map[*pgMember]string{f0: "300", a: "420", f2: "280"})
}

// The new F1 may see exactly what he is paid for: nothing of the old branch, not even from the second of the move.
func TestPG_MovedMemberShowsOnlyTheNewBranch(t *testing.T) {
	p := newPgEnv(t)
	f0, a, f2 := p.branch() // 70 / 40
	linked := time.Now().UTC().Add(-48 * time.Hour)
	b := f0.child("F1", linked)
	p.agree(f0, b, "50", "10", linked)
	f2.trade("old", "3", time.Now().Add(-time.Hour))

	at := time.Now().UTC().Truncate(time.Second)
	f2.trade("paid-first", "5", at)
	equal(t, http.StatusOK, p.superPost("/tree/move-branch", moveBody(a, b)))
	f2.trade("arrived-late", "7", at)
	for _, ticket := range []string{"paid-first", "arrived-late"} {
		p.requireShares(f0.tenant, ticket, map[*pgMember]string{f0: "300", a: "420", f2: "280"})
	}
	equal(t, 1, p.count(`SELECT COUNT(*) FROM tenant_users u JOIN tree_history h ON h.tenant_user_id = u.id
		WHERE u.id = $1 AND h.effective_to = u.linked_at AND u.linked_at = date_trunc('second', u.linked_at)`, f2.id))

	node := func(viewer *pgMember) string {
		t.Helper()
		code, body := p.do(viewer.token(), http.MethodGet, "/tree/"+viewer.path(), "")
		equal(t, http.StatusOK, code, body)
		var res struct {
			Data struct {
				Downlines []struct {
					ID         uuid.UUID
					Lots       string `json:"total_lots"`
					Commission string `json:"total_commission"`
				}
			}
		}
		if err := json.Unmarshal([]byte(body), &res); err != nil {
			t.Fatal(err)
		}
		for _, d := range res.Data.Downlines {
			if d.ID == f2.id {
				return d.Lots + " lots, " + d.Commission
			}
		}
		return "absent"
	}
	equal(t, "0 lots, 0", node(b))
	equal(t, "absent", node(a))
	for _, ticket := range []string{"old", "paid-first", "arrived-late"} {
		if code, body := p.do(b.token(), http.MethodGet, "/trades/"+ticket, ""); code == http.StatusOK {
			t.Fatal("the new F1 opened", ticket, body)
		}
	}
	_, body := p.do(b.token(), http.MethodGet, "/trades", "")
	if strings.Contains(body, "arrived-late") || strings.Contains(body, "paid-first") {
		t.Fatal("the new F1 lists a trade of the old branch", body)
	}

	f2.trade("new", "2", at.Add(3*time.Second))
	p.requireShares(f0.tenant, "new", map[*pgMember]string{f0: "500", b: "450", f2: "50"})
	equal(t, "2 lots, 50", node(b))
	code, body := p.do(b.token(), http.MethodGet, "/trades/new", "")
	equal(t, http.StatusOK, code, body)
	code, body = f0.clawback("cb-old", "arrived-late", "1000", "USD")
	equal(t, http.StatusOK, code, body)
	equal(t, "2 lots, 50", node(b), "a recall of the old branch stays there")
	equal(t, "17 lots, 610", node(f0))
}

func TestPG_ReplaceF0SplitsByTheTreeAtCloseTime(t *testing.T) {
	p := newPgEnv(t)
	old, f1, f2 := p.branch()
	p.exec(`UPDATE tenant_users SET tree_path = id::text, referral_code = 'MASTER' WHERE id = $1`, old.id)
	p.exec(`UPDATE tenant_users SET tree_path = $2 || '/' || $3 || '/' || $1 WHERE id::text = $1`, f2.id.String(), old.id.String(), f1.id.String())
	p.exec(`INSERT INTO trading_accounts (id, tenant_id, tenant_user_id, account_number) VALUES ($1, $2, $1, 'old-f0')`, old.id, old.tenant)
	next, unowned := old.outsider(), p.account(old.tenant, nil)
	before := time.Now().UTC().Add(-time.Hour)
	balance := old.balance()

	code, _ := p.call(p.admin("OPERATOR", old.tenant), http.MethodPost, "/tree/replace-f0", replaceBody(next, ""))
	equal(t, http.StatusForbidden, code)
	equal(t, http.StatusBadRequest, p.superPost("/tree/replace-f0", replaceBody(f2, "")), "a linked member")
	equal(t, http.StatusBadRequest, p.superPost("/tree/replace-f0", replaceBody(old, "")), "the F0 himself")

	code, body := p.call(p.super, http.MethodPost, "/tree/replace-f0", replaceBody(next, ""))
	equal(t, http.StatusOK, code, body)
	contains(t, body, `"referral_code":"MASTER"`)
	contains(t, body, next.id.String())
	p.requireTree(old.tenant)
	equal(t, next.id.String()+"/"+f1.id.String()+"/"+f2.id.String(), p.text(`SELECT tree_path FROM tenant_users WHERE id = $1`, f2.id))
	equal(t, 1, p.count(`SELECT COUNT(*) FROM tenant_users WHERE id = $1 AND role = 'F2' AND referral_code IS NULL AND parent_tenant_user_id IS NULL AND linked_at IS NULL`, old.id))
	equal(t, balance, old.balance())
	equal(t, 1, p.count(`SELECT COUNT(*) FROM commission_agreements a JOIN commission_agreements b
		ON b.child_tenant_user_id = a.child_tenant_user_id AND b.rate = a.rate AND b.effective_from = a.effective_to
		WHERE a.parent_tenant_user_id = $1 AND b.parent_tenant_user_id = $2 AND b.effective_to IS NULL`, old.id, next.id))

	after := time.Now().Add(2 * time.Second)
	f2.trade("f2-before", "1", before)
	f2.trade("f2-after", "1", after)
	f1.trade("f1-before", "1", before)
	f1.trade("f1-after", "1", after)
	f1.trade("f1-before-link", "1", before.Add(-72*time.Hour))
	next.trade("next-before", "1", before)
	next.trade("next-after", "1", after)
	old.trade("old-before", "1", before)
	old.trade("old-after", "1", after)
	p.unownedTrade(old.tenant, unowned, "unowned-before", before)
	p.unownedTrade(old.tenant, unowned, "unowned-after", after)
	for ticket, want := range map[string]map[*pgMember]string{
		"f2-before":      {old: "300", f1: "420", f2: "280"},
		"f2-after":       {next: "300", f1: "420", f2: "280"},
		"f1-before":      {old: "300", f1: "700"},
		"f1-after":       {next: "300", f1: "700"},
		"f1-before-link": {old: "1000"},
		"next-before":    {old: "1000"},
		"next-after":     {next: "1000"},
		"old-before":     {old: "1000"},
		"old-after":      {next: "1000"},
		"unowned-before": {old: "1000"},
		"unowned-after":  {next: "1000"},
	} {
		p.requireShares(old.tenant, ticket, want)
	}

	// The first F0 comes back: his two terms stay apart and the trades of the first one stay his.
	equal(t, http.StatusOK, p.superPost("/tree/replace-f0", replaceBody(old, "BACK1")))
	p.requireTree(old.tenant)
	f2.trade("f2-before-both", "1", before.Add(time.Minute))
	f2.trade("f2-again", "1", time.Now().Add(2*time.Second))
	p.requireShares(old.tenant, "f2-before-both", map[*pgMember]string{old: "300", f1: "420", f2: "280"})
	p.requireShares(old.tenant, "f2-again", map[*pgMember]string{old: "300", f1: "420", f2: "280"})

	// Someone who never signed in can be appointed, but only with his broker identity.
	var userID int64
	p.scan(&userID, `INSERT INTO users (email) VALUES ($1) RETURNING id`, uuid.NewString()+"@pg.test")
	fresh := fmt.Sprintf(`{"tenant_id":%q,"new_user_id":%d,"reason":"new"%%s}`, old.tenant, userID)
	equal(t, http.StatusBadRequest, p.superPost("/tree/replace-f0", fmt.Sprintf(fresh, "")))
	equal(t, http.StatusOK, p.superPost("/tree/replace-f0", fmt.Sprintf(fresh, `,"external_uuid":"fresh"`)))
	p.requireTree(old.tenant)
	equal(t, "BACK1", p.text(`SELECT referral_code FROM tenant_users WHERE tenant_id = $1 AND role = 'F0'`, old.tenant))
}

// listed maps the caller's trades to the rebate shown for each, reading every page.
func (m *pgMember) listed(pageSize int) map[string]string {
	m.p.t.Helper()
	got := map[string]string{}
	for page := 1; ; page++ {
		code, body := m.p.do(m.token(), http.MethodGet, fmt.Sprintf("/trades?page=%d&page_size=%d", page, pageSize), "")
		equal(m.p.t, http.StatusOK, code, body)
		var res struct {
			Data []struct {
				Ticket    string
				RebateUsd string
			}
		}
		if err := json.Unmarshal([]byte(body), &res); err != nil {
			m.p.t.Fatal(err, body)
		}
		for _, r := range res.Data {
			got[r.Ticket] = r.RebateUsd
		}
		if len(res.Data) < pageSize {
			return got
		}
	}
}

func TestPG_FormerF0SeesWhatHeWasPaid(t *testing.T) {
	p := newPgEnv(t)
	for _, role := range []string{"F2", "F1"} {
		old, f1, f2 := p.branch()
		p.exec(`UPDATE tenant_users SET tree_path = id::text, referral_code = 'MASTER' WHERE id = $1`, old.id)
		p.exec(`UPDATE tenant_users SET tree_path = $2 || '/' || id, referral_code = 'BRANCH' WHERE id = $1`, f1.id, old.id.String())
		p.exec(`INSERT INTO trading_accounts (id, tenant_id, tenant_user_id, account_number) VALUES ($1, $2, $1, 'old-f0')`, old.id, old.tenant)
		old.trade("own", "1", yesterday())
		f2.trade("split", "1", yesterday())
		equal(t, http.StatusOK, p.superPost("/tree/replace-f0", replaceBody(old.outsider(), "")))
		equal(t, "1000", old.listed(20)["own"], "unlinked")

		code := map[string]string{"F1": "MASTER", "F2": "BRANCH"}[role]
		status, body := old.link(code)
		equal(t, http.StatusOK, status, body)
		equal(t, "1000", old.listed(20)["own"], role)
		status, body = p.do(old.token(), http.MethodGet, "/trades/own", "")
		equal(t, http.StatusOK, status, body)
		contains(t, body, map[string]string{"F1": `"branchAmount":"1000"`, "F2": `"rebate":"1000"`}[role])
		// The former F0 may now belong to the branch, but his cut is still not the F1's to see.
		equal(t, "700", f1.listed(20)["split"], role)
	}
}

func TestPG_TopAgentsCountABranchFromTheMove(t *testing.T) {
	p := newPgEnv(t)
	f0, a, f2 := p.branch() // 70 / 40
	linked := time.Now().UTC().Add(-48 * time.Hour)
	b := f0.child("F1", linked)
	p.agree(f0, b, "50", "10", linked)
	f2.trade("old", "3", yesterday())
	show := func() string {
		o, _ := f0.overview()
		got := map[string]string{}
		for _, agent := range o.TopAgents {
			got[agent.ID] = agent.Lots + " lots, keep " + agent.KeepAmount
		}
		return "A " + got[a.id.String()] + "; B " + got[b.id.String()]
	}
	equal(t, "A 3 lots, keep 300; B 0 lots, keep 0", show())
	equal(t, http.StatusOK, p.superPost("/tree/move-branch", moveBody(a, b)))
	equal(t, "A 0 lots, keep 0; B 0 lots, keep 0", show(), "B did not bring the old trade")
	f2.trade("new", "2", time.Now().Add(3*time.Second))
	equal(t, "A 0 lots, keep 0; B 2 lots, keep 500", show())
}

// The tree reads every rate at once: an ended deal, one that starts later and another F1's deal must not slip in.
func TestPG_TreeShowsTheRatesInForce(t *testing.T) {
	p := newPgEnv(t)
	now := time.Now().UTC()
	f0 := p.member("1")
	a, b := f0.child("F1", now.AddDate(0, 0, -20)), f0.child("F1", now.AddDate(0, 0, -20))
	a2, b2 := a.child("F2", now.AddDate(0, 0, -10)), b.child("F2", now.AddDate(0, 0, -10))
	p.deal(f0, &a.id, "60", now.AddDate(0, 0, -20))
	p.exec(`UPDATE commission_agreements SET effective_to = $2 WHERE child_tenant_user_id = $1`, a.id, now.AddDate(0, 0, -5))
	p.deal(f0, &a.id, "70", now.AddDate(0, 0, -5))
	p.deal(f0, &a.id, "90", now.AddDate(0, 0, 1))
	p.deal(a, nil, "0", now.AddDate(0, 0, -5)) // a deal of 0% is a deal
	p.deal(b, nil, "35", now.AddDate(0, 0, -20))
	p.exec(`UPDATE commission_agreements SET effective_to = $2 WHERE parent_tenant_user_id = $1`, b.id, now.AddDate(0, 0, -5))

	repo := repository.NewAgreementRepository(p.db)
	rates, err := repo.RatesInForce(context.Background(), f0.tenant, []uuid.UUID{f0.id, a.id, b.id}, now)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, 1, len(rates.R1), "R1 deals in force")
	equal(t, "70", rates.R1[a.id].String())
	equal(t, 1, len(rates.R2), "R2 deals in force")
	equal(t, "0", rates.R2[a.id].String())

	downline := func(m *pgMember) map[string]string {
		t.Helper()
		code, body := p.do(m.token(), http.MethodGet, "/tree/"+m.path(), "")
		equal(t, http.StatusOK, code, body)
		var res struct {
			Data struct {
				Downlines []struct {
					ID   uuid.UUID `json:"id"`
					Rate *string   `json:"rebate_rate"`
				}
			}
		}
		if err := json.Unmarshal([]byte(body), &res); err != nil {
			t.Fatal(err, body)
		}
		got := map[string]string{}
		for _, n := range res.Data.Downlines {
			got[n.ID.String()] = "none"
			if n.Rate != nil {
				got[n.ID.String()] = *n.Rate
			}
		}
		return got
	}
	got := downline(f0)
	equal(t, "70 none 0 none", got[a.id.String()]+" "+got[b.id.String()]+" "+got[a2.id.String()]+" "+got[b2.id.String()], "F0's tree")
	equal(t, "0", downline(a)[a2.id.String()], "F1's tree")
}

// Close times are whole seconds, so many trades share one: no page may repeat or skip them.
func TestPG_PagesNeverSkipTradesOfTheSameSecond(t *testing.T) {
	p := newPgEnv(t)
	_, _, m := p.branch()
	p.exec(`INSERT INTO transactions (tenant_id, tenant_user_id, trading_account_id, external_transaction_id, symbol, lots, close_time, rebate_amount, rebate_usd, status)
		SELECT $1, $2, $2, 'same-' || i, 'X', 1, $3, 0, 0, 'PROCESSED' FROM generate_series(1, 95) i`, m.tenant, m.id, yesterday().Truncate(time.Second))
	equal(t, 95, len(m.listed(10)))
	// Without a total order the database may answer each page in another one, e.g. after a settlement took the trades.
	_, body := p.do(m.token(), http.MethodGet, "/trades?page=1&page_size=1", "")
	contains(t, body, p.text(`SELECT '"ticket":"' || external_transaction_id || '"' FROM transactions WHERE tenant_id = $1 ORDER BY id DESC LIMIT 1`, m.tenant))
}

func TestPG_TreeChangesTakeTurns(t *testing.T) {
	p := newPgEnv(t)
	for range 10 {
		f0, a, _ := p.branch()
		p.exec(`UPDATE tenant_users SET tree_path = id::text, referral_code = 'MASTER' WHERE id = $1`, f0.id)
		p.exec(`UPDATE tenant_users SET tree_path = $2 || '/' || id, referral_code = 'BRANCHA' WHERE id = $1`, a.id, f0.id.String())
		p.exec(`UPDATE tenant_users SET tree_path = $2 || '/' || id WHERE parent_tenant_user_id = $1`, a.id, f0.id.String()+"/"+a.id.String())
		b := f0.child("F1", time.Now().UTC().Add(-48*time.Hour))
		joining, next := f0.outsider(), f0.outsider()
		link := func() int {
			code, _ := p.do(joining.token(), http.MethodPost, "/tree/link", fmt.Sprintf(`{"tenant_id":%q,"tenant_user_id":%q,"referral_code":"BRANCHA"}`, f0.tenant, joining.id))
			return code
		}
		rate := func() int {
			return p.superPost("/agreements/r1", fmt.Sprintf(`{"tenant_id":%q,"f0_tenant_user_id":%q,"f1_tenant_user_id":%q,"rate":"60"}`, f0.tenant, f0.id, a.id))
		}
		codes := parallel(link,
			func() int { return p.superPost("/tree/move-branch", moveBody(a, b)) },
			func() int { return p.superPost("/tree/replace-f0", replaceBody(next, "")) },
			rate, rate, rate)
		equal(t, 3, tally(codes[:3], http.StatusOK), codes)
		p.requireTree(f0.tenant)

		parent := p.text(`SELECT parent_tenant_user_id::text FROM tenant_users WHERE id = $1`, joining.id)
		if parent == b.id.String() {
			equal(t, a.id.String(), p.text(`SELECT parent_tenant_user_id::text FROM tree_history WHERE tenant_user_id = $1`, joining.id))
		} else {
			equal(t, a.id.String(), parent)
			equal(t, 0, p.count(`SELECT COUNT(*) FROM tree_history WHERE tenant_user_id = $1`, joining.id))
		}
		equal(t, 1, p.notices(a, "MEMBER_LINKED"))
		equal(t, 1, p.count(`SELECT COUNT(*) FROM outbox_messages WHERE topic = 'partner-events' AND convert_from(payload, 'UTF8')::jsonb->>'type' = 'member.linked' AND convert_from(payload, 'UTF8')::jsonb->>'tenant_id' = $1`, f0.tenant.String()))
		equal(t, next.id.String(), p.text(`SELECT string_agg(parent_tenant_user_id::text, ',') FROM commission_agreements WHERE child_tenant_user_id = $1 AND effective_to IS NULL`, a.id))
	}
}

func TestPG_RateNotices(t *testing.T) {
	p := newPgEnv(t)
	f0, f1, f2 := p.branch()
	set := func(route, rate string) {
		t.Helper()
		code, body := p.call(p.super, http.MethodPost, "/agreements/"+route, fmt.Sprintf(
			`{"tenant_id":%q,"f0_tenant_user_id":%q,"f1_tenant_user_id":%q,"rate":%q}`, f0.tenant, f0.id, f1.id, rate))
		equal(t, http.StatusOK, code, body)
	}
	set("r1", "70") // unchanged
	set("r2", "40")
	equal(t, 0, p.notices(f1, "RATE_CHANGED")+p.notices(f2, "RATE_CHANGED"))
	set("r1", "61.5")
	equal(t, "1/0", fmt.Sprint(p.notices(f1, "RATE_CHANGED"), "/", p.notices(f2, "RATE_CHANGED")))
	set("r2", "33")
	equal(t, "1/1", fmt.Sprint(p.notices(f1, "RATE_CHANGED"), "/", p.notices(f2, "RATE_CHANGED")))
	text := p.text(`SELECT convert_from(payload, 'UTF8')::jsonb->'data'->>'message' FROM outbox_messages WHERE service = 'wallet-svc-notices' AND convert_from(payload, 'UTF8')::jsonb->'data'->>'tenant_user_id' = $1`, f2.id.String())
	if strings.Contains(text, "33") {
		t.Fatal("an F2 may not read the R2 of his F1:", text)
	}
}

func TestPG_SuspendedMemberStillEarns(t *testing.T) {
	p := newPgEnv(t)
	f0, _, f2 := p.branch()
	member := func(m *pgMember, action string) string { return "/members/" + m.path() + "/" + action }
	const reason = `{"reason":"fraud check"}`

	code, body := p.call(p.super, http.MethodPost, member(f0, "suspend"), reason)
	equal(t, http.StatusConflict, code)
	contains(t, body, "member_is_f0")
	code, _ = p.call(p.admin("OPERATOR"), http.MethodPost, member(f2, "suspend"), reason)
	equal(t, http.StatusForbidden, code, "operator without the tenant")
	equal(t, http.StatusBadRequest, p.superPost(member(f2, "suspend"), `{"reason":""}`))

	f2.payout = uuid.New()
	p.exec(`INSERT INTO user_wallets (id, tenant_id, tenant_user_id, wallet_address, status, is_default) VALUES ($1, $2, $3, $4, 'ACTIVE', TRUE)`,
		f2.payout, f2.tenant, f2.id, "0x2222222222222222222222222222222222222222")
	code, body = f2.adjust("100", "seed-f2")
	equal(t, http.StatusOK, code, body)
	asAdmin := func() int {
		return p.superPost("/withdrawals/request", fmt.Sprintf(
			`{"tenant_id":%q,"tenant_user_id":%q,"user_wallet_id":%q,"amount":"10","idempotency_key":%q}`, f2.tenant, f2.id, f2.payout, uuid.NewString()))
	}

	op := p.admin("OPERATOR", f0.tenant)
	code, body = p.call(op, http.MethodPost, member(f2, "suspend"), reason)
	equal(t, http.StatusOK, code, body)
	code, body = p.call(op, http.MethodPost, member(f2, "suspend"), reason)
	equal(t, http.StatusConflict, code)
	contains(t, body, "member_state_unchanged")
	equal(t, "fraud check/"+op.String(), p.text(`SELECT status_reason || '/' || status_changed_by FROM tenant_users WHERE id = $1 AND status = 'SUSPENDED'`, f2.id))
	equal(t, 1, p.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE admin_id = $1 AND action = 'member.suspend' AND category = 'MEMBER'`, op))
	equal(t, 1, p.notices(f2, "MEMBER_SUSPENDED"))
	equal(t, 0, p.count(`SELECT COUNT(*) FROM outbox_messages WHERE service = 'wallet-svc-notices' AND convert_from(payload, 'UTF8')::jsonb->'data'->>'tenant_user_id' = $1 AND convert_from(payload, 'UTF8') LIKE '%fraud check%'`, f2.id.String()))

	code, _ = f2.withdraw("10", "own")
	equal(t, http.StatusForbidden, code)
	equal(t, http.StatusUnprocessableEntity, asAdmin())
	equal(t, 0, f2.withdrawals())
	f2.trade("while-suspended", "1", time.Now())
	p.requireShares(f0.tenant, "while-suspended", map[*pgMember]string{f0: "300", f2: "280", {id: uuid.MustParse(p.text(`SELECT parent_tenant_user_id::text FROM tenant_users WHERE id = $1`, f2.id))}: "420"})

	equal(t, http.StatusOK, p.superPost(member(f2, "activate"), reason))
	equal(t, http.StatusConflict, p.superPost(member(f2, "activate"), reason))
	equal(t, 1, p.notices(f2, "MEMBER_REACTIVATED"))
	code, body = f2.withdraw("10", "own")
	equal(t, http.StatusCreated, code, body)

	// Suspended members cannot be made F0, or the tenant would have an F0 nobody can suspend.
	next := f0.outsider()
	equal(t, http.StatusOK, p.superPost(member(next, "suspend"), reason))
	equal(t, http.StatusUnprocessableEntity, p.superPost("/tree/replace-f0", replaceBody(next, "NEWCODE")))
}

type payoutWallet struct {
	ID       uuid.UUID
	Status   string
	UsableAt *time.Time `json:"usable_at"`
	Default  bool       `json:"is_default"`
}

// requestCode sends a code for the address; earlier codes are aged so the one-minute limit does not apply.
func (m *pgMember) requestCode(address string) (code int, body string, id uuid.UUID, otp string) {
	m.p.t.Helper()
	m.p.exec(`UPDATE wallet_otps SET created_at = created_at - interval '2 minutes' WHERE user_wallet_id IN (SELECT id FROM user_wallets WHERE tenant_user_id = $1)`, m.id)
	code, body = m.p.do(m.token(), http.MethodPost, "/payout-wallets", fmt.Sprintf(`{"tenant_id":%q,"tenant_user_id":%q,"wallet_address":%q}`, m.tenant, m.id, address))
	var res struct {
		Data struct {
			Wallet payoutWallet
			Otp    string `json:"otp_code"`
		}
	}
	_ = json.Unmarshal([]byte(body), &res)
	return code, body, res.Data.Wallet.ID, res.Data.Otp
}

func (m *pgMember) enterCode(id uuid.UUID, otp string) (int, string, payoutWallet) {
	m.p.t.Helper()
	code, body := m.p.do(m.token(), http.MethodPost, "/payout-wallets/verify-otp", fmt.Sprintf(
		`{"tenant_id":%q,"tenant_user_id":%q,"user_wallet_id":%q,"otp_code":%q}`, m.tenant, m.id, id, otp))
	var res struct{ Data payoutWallet }
	_ = json.Unmarshal([]byte(body), &res)
	return code, body, res.Data
}

func (m *pgMember) addWallet(address string) payoutWallet {
	m.p.t.Helper()
	code, body, id, otp := m.requestCode(address)
	equal(m.p.t, http.StatusCreated, code, body)
	code, body, w := m.enterCode(id, otp)
	equal(m.p.t, http.StatusOK, code, body)
	return w
}

func (m *pgMember) remove(id uuid.UUID) (int, string) {
	return m.p.do(m.token(), http.MethodDelete, "/payout-wallets/"+id.String(), "")
}

const (
	addrA = "0x00000000000000000000000000000000000000aa"
	addrB = "0x00000000000000000000000000000000000000bb"
	addrC = "0x00000000000000000000000000000000000000cc"
)

func TestPG_PayoutWalletCooldown(t *testing.T) {
	t.Setenv("APP_ENV", "local")
	p := newPgEnv(t)
	m := p.member("500")
	p.exec(`DELETE FROM user_wallets WHERE id = $1`, m.payout)

	a := m.addWallet(addrA)
	if a.UsableAt != nil {
		t.Fatal("the first address has no cooldown")
	}
	if again := m.addWallet(addrA); again.ID != a.ID || again.UsableAt != nil {
		t.Fatal("verifying an active address again adds none")
	}
	equal(t, 1, p.notices(m, "PAYOUT_WALLET_CHANGED"))

	b := m.addWallet(addrB)
	if b.UsableAt == nil || time.Until(*b.UsableAt) < 23*time.Hour || time.Until(*b.UsableAt) > 24*time.Hour {
		t.Fatal("a second address waits a day, got", b.UsableAt)
	}
	equal(t, 2, p.notices(m, "PAYOUT_WALLET_CHANGED"))
	if again := m.addWallet(addrB); again.UsableAt == nil || !again.UsableAt.Equal(*b.UsableAt) {
		t.Fatal("verifying it again neither ends nor extends the wait")
	}
	m.payout = b.ID
	code, body := m.withdraw("10", "cooling")
	equal(t, http.StatusUnprocessableEntity, code, body)
	contains(t, body, "payout_wallet_cooling_down")

	// The auto-withdraw keeps the reason and waits for the next day instead of retrying every minute.
	m.enableAuto("20")
	p.run()
	equal(t, 0, m.withdrawals())
	equal(t, 1, p.count(`SELECT COUNT(*) FROM auto_withdraw_configs WHERE tenant_user_id = $1 AND last_attempt_at IS NOT NULL AND last_error <> ''`, m.id))

	// Removing and adding the address again must not be a way around the wait.
	code, body = m.remove(b.ID)
	equal(t, http.StatusOK, code, body)
	if back := m.addWallet(addrB); back.UsableAt == nil || time.Until(*back.UsableAt) < 23*time.Hour {
		t.Fatal("got", back.UsableAt)
	}
	m.payout = a.ID
	m.mustWithdraw("10", "old address", "PENDING")
}

func TestPG_RemovePayoutWallet(t *testing.T) {
	t.Setenv("APP_ENV", "local")
	p := newPgEnv(t)
	m, stranger := p.member("500"), p.member("1")
	p.exec(`DELETE FROM user_wallets WHERE id = $1`, m.payout)
	a, b, c := m.addWallet(addrA), m.addWallet(addrB), m.addWallet(addrC)
	p.exec(`UPDATE user_wallets SET usable_at = NULL WHERE tenant_user_id = $1`, m.id)

	code, _ := stranger.remove(c.ID)
	equal(t, http.StatusNotFound, code)
	code, _ = p.call(p.super, http.MethodDelete, "/payout-wallets/"+c.ID.String(), "")
	equal(t, http.StatusForbidden, code)

	m.payout = c.ID
	m.enableAuto("20")
	id := m.mustWithdraw("10", "w", "PENDING")
	code, body := m.remove(c.ID)
	equal(t, http.StatusConflict, code, body)
	contains(t, body, "wallet_in_use")
	p.exec(`UPDATE withdrawals SET status = 'FAILED' WHERE id = $1`, id)

	state := func(want string) {
		t.Helper()
		equal(t, want, p.text(`SELECT string_agg(right(wallet_address, 2) || ':' || status || ':' || is_default, ' ' ORDER BY wallet_address) FROM user_wallets WHERE tenant_user_id = $1`, m.id))
	}
	code, body = m.remove(c.ID)
	equal(t, http.StatusOK, code, body)
	state("aa:ACTIVE:false bb:ACTIVE:true cc:DISABLED:false")
	equal(t, 1, p.count(`SELECT COUNT(*) FROM auto_withdraw_configs WHERE tenant_user_id = $1 AND NOT enabled AND user_wallet_id IS NULL`, m.id))
	code, _ = m.remove(c.ID)
	equal(t, http.StatusNotFound, code, "already removed")
	code, _ = m.withdraw("10", "removed")
	equal(t, http.StatusBadRequest, code)

	code, _ = m.remove(a.ID)
	equal(t, http.StatusOK, code)
	state("aa:DISABLED:false bb:ACTIVE:true cc:DISABLED:false")

	// A code sent before the removal does not bring the address back.
	_, _, pending, otp := m.requestCode(addrA)
	code, _ = m.remove(pending)
	equal(t, http.StatusOK, code)
	code, _, _ = m.enterCode(pending, otp)
	equal(t, http.StatusBadRequest, code)
	code, _ = m.remove(b.ID)
	equal(t, http.StatusOK, code)
	state("aa:DISABLED:false bb:DISABLED:false cc:DISABLED:false")

	// A withdrawal and a removal at the same moment: never a withdrawal to an address that is gone.
	for i := range 10 {
		r := p.member("100")
		codes := parallel(
			func() int { code, _ := r.withdraw("10", fmt.Sprint(i)); return code },
			func() int { code, _ := r.remove(r.payout); return code })
		if codes[0] == http.StatusCreated {
			equal(t, http.StatusConflict, codes[1])
		} else {
			equal(t, http.StatusOK, codes[1])
			equal(t, 0, r.withdrawals())
		}
	}
}

func TestPG_RegisterWalletScreensAndUsesContactEmail(t *testing.T) {
	t.Setenv("APP_ENV", "local")
	p := newPgEnv(t)
	m := p.member("1")
	p.screen = func(context.Context, string) (bool, error) { return true, nil }
	code, body, _, _ := m.requestCode(addrA)
	equal(t, http.StatusUnprocessableEntity, code)
	contains(t, body, "address_sanctioned")
	p.screen = func(context.Context, string) (bool, error) { return false, errors.New("rpc down at 10.0.0.1") }
	code, body, _, _ = m.requestCode(addrA)
	equal(t, http.StatusServiceUnavailable, code)
	if strings.Contains(body, "10.0.0.1") {
		t.Fatal("leaks the RPC error:", body)
	}
	equal(t, 1, p.count(`SELECT COUNT(*) FROM user_wallets WHERE tenant_user_id = $1`, m.id), "nothing saved")

	p.screen = nil
	contact := m.id.String() + "@contact.test"
	p.exec(`UPDATE tenant_users SET contact_email = $2 WHERE id = $1`, m.id, contact)
	p.exec(`UPDATE users SET email_verified = FALSE WHERE id = $1`, m.userID)
	code, body, id, _ := m.requestCode(addrA)
	equal(t, http.StatusCreated, code, body)
	equal(t, contact, p.text(`SELECT convert_from(payload, 'UTF8')::jsonb->>'recipient' FROM outbox_messages WHERE key = $1`, id.String()))
}
