//go:build pgintegration

package module

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
)

func TestPG_ProviderEmailChangeTellsThePreviousAddress(t *testing.T) {
	p := newPGEnv(t, "local")
	_, tok := p.admin("SUPER_ADMIN")
	b := newBroker(t)
	_, c := p.tenant(tok, b)
	first, second := c+"@pg.test", "new-"+c+"@pg.test"
	login := func(email string, verified bool) reply {
		t.Helper()
		claims := identity("sub", email, "An")
		claims["email_verified"] = verified
		return p.want(200, p.finish(p.begin(b, c, testRedirect, claims)))
	}
	member := str(login(first, true).data, "tenant_user_id")
	contact := func() (v string) {
		p.scan(&v, `SELECT COALESCE(contact_email, 'null') FROM tenant_users WHERE id = $1`, member)
		return v
	}
	notices := func() (n int) {
		p.scan(&n, `SELECT COUNT(*) FROM outbox_messages WHERE key = $1`, member)
		return n
	}
	if contact() != first || notices() != 0 {
		t.Fatalf("after the first login: contact %s, %d notices", contact(), notices())
	}
	// A membership from before the column stores the address already in use silently
	p.exec(`UPDATE tenant_users SET contact_email = NULL WHERE id = $1`, member)
	login(first, true)
	login(strings.ToUpper(first), true)
	if contact() != first || notices() != 0 {
		t.Fatalf("after the backfill: contact %s, %d notices", contact(), notices())
	}
	login(second, false)
	if contact() != first {
		t.Fatal("an unverified email replaced the contact email")
	}

	// Two logins report the same change at once: one notice
	callbacks := []map[string]string{p.begin(b, c, testRedirect, identity("sub", second, "An"))}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p.finish(callbacks[0])
		}()
	}
	wg.Wait()
	login(second, true)
	if contact() != second || notices() != 1 {
		t.Fatalf("after the change: contact %s, %d notices", contact(), notices())
	}
	told := func(previous, next string) {
		t.Helper()
		var payload []byte
		p.scan(&payload, `SELECT payload FROM outbox_messages WHERE key = $1 AND service = 'wallet-svc-notifications' AND topic = 'notification-events'`, member)
		var ev contracts.NotificationEvent
		if err := json.Unmarshal(payload, &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Recipient != previous || ev.Channel != contracts.ChannelMember || ev.Data["kind"] != string(contracts.NoticeContactEmail) || strings.Contains(string(payload), next) {
			t.Fatalf("notice = %s", payload)
		}
	}
	told(first, second)

	// Without a stored contact email the address in use is users.email, so a different first value is a change too
	third := "third-" + c + "@pg.test"
	p.exec(`DELETE FROM outbox_messages WHERE key = $1`, member)
	p.exec(`UPDATE tenant_users SET contact_email = NULL WHERE id = $1`, member)
	login(third, true)
	login(third, true)
	if contact() != third || notices() != 1 {
		t.Fatalf("after a different first value: contact %s, %d notices", contact(), notices())
	}
	told(first, third)
	var shared string
	p.scan(&shared, `SELECT u.email FROM users u JOIN tenant_users tu ON tu.user_id = u.id WHERE tu.id = $1`, member)
	if shared != first {
		t.Fatalf("users.email = %s", shared)
	}
}

func TestPG_TenantAccountsAndBillingEmail(t *testing.T) {
	p := newPGEnv(t, "local")
	_, super := p.admin("SUPER_ADMIN")
	tenant := str(p.want(201, p.call("POST", "/admin/tenants", super, map[string]string{"code": code(), "name": "Mine"})).data, "id")

	create := func(all bool, ids ...string) reply {
		return p.call("POST", "/admin/admins", super, map[string]any{"email": code() + "@pg.test", "name": "Broker", "role": "TENANT", "all_tenants": all, "tenant_ids": ids})
	}
	p.want(422, create(false))
	p.want(422, create(true, tenant))
	made := p.want(201, create(false, tenant)).data["admin"].(map[string]any)
	if made["role"] != "TENANT" {
		t.Fatalf("admin = %v", made)
	}
	path := "/admin/admins/" + str(made, "id")
	p.want(422, p.call("PATCH", path, super, map[string]any{"tenant_ids": []string{}}))
	p.want(422, p.call("PATCH", path, super, map[string]any{"all_tenants": true}))

	// An all-tenants operator becomes a broker's account only with its tenants named
	op, _ := p.admin("OPERATOR")
	p.exec(`UPDATE admins SET all_tenants = TRUE WHERE id = $1`, op)
	p.want(422, p.call("PATCH", "/admin/admins/"+op.String(), super, map[string]any{"role": "TENANT", "tenant_ids": []string{tenant}}))
	p.want(200, p.call("PATCH", "/admin/admins/"+op.String(), super, map[string]any{"role": "TENANT", "all_tenants": false, "tenant_ids": []string{tenant}}))

	broker, err := p.mod.jwtManager.GenerateAdminAccessToken(str(made, "id"), "TENANT")
	if err != nil {
		t.Fatal(err)
	}
	me := p.want(200, p.call("GET", "/admin/me", broker, nil))
	if ids := me.data["tenant_ids"].([]any); me.data["role"] != "TENANT" || me.data["all_tenants"] != false || len(ids) != 1 || ids[0] != tenant {
		t.Fatal(me.raw)
	}
	for _, r := range [][2]string{{"GET", "/admin/tenants/" + tenant + "/connection"}, {"GET", "/admin/admins"}, {"POST", "/admin/admins"}, {"PATCH", "/admin/tenants/" + tenant}} {
		p.want(403, p.call(r[0], r[1], broker, map[string]string{}))
	}

	for _, bad := range []string{"nope", "Ann <a@b.co>", "a@b.co, c@d.co"} {
		p.want(400, p.call("PATCH", "/admin/tenants/"+tenant, super, map[string]string{"billing_email": bad}))
	}
	if r := p.want(200, p.call("PATCH", "/admin/tenants/"+tenant, super, map[string]string{"billing_email": " bill@broker.test "})); str(r.data, "billing_email") != "bill@broker.test" {
		t.Fatal(r.raw)
	}
	// Another change keeps it
	if r := p.want(200, p.call("PATCH", "/admin/tenants/"+tenant, super, map[string]string{"name": "Renamed"})); str(r.data, "billing_email") != "bill@broker.test" {
		t.Fatal(r.raw)
	}
	var audited int
	p.scan(&audited, `SELECT COUNT(*) FROM admin_audit_logs WHERE tenant_id = $1 AND new_value->>'billing_email' = 'bill@broker.test'`, uuid.MustParse(tenant))
	if audited != 2 {
		t.Fatalf("audit rows with the billing email = %d", audited)
	}
	p.want(200, p.call("PATCH", "/admin/tenants/"+tenant, super, map[string]string{"billing_email": ""}))
}
