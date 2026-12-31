//go:build pgintegration

package module

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
)

// A client the broker placed signs in for the first time through the real endpoints.
func TestPG_FirstSignInClaimsThePlacedMembership(t *testing.T) {
	p := newPGEnv(t, "local")
	_, tok := p.admin("SUPER_ADMIN")
	b := newBroker(t)
	id, c := p.tenant(tok, b)
	place := func(sub, role string, parent *uuid.UUID) uuid.UUID {
		t.Helper()
		member := uuid.New()
		var user int64
		p.scan(&user, `INSERT INTO users (email) VALUES ($1) RETURNING id`, contracts.UnclaimedEmail(member))
		p.exec(`INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, display_name, role, parent_tenant_user_id, linked_at)
			VALUES ($1, $2, $3, $4, $4, $5, $6, NOW())`, member, id, user, sub, role, parent)
		return member
	}
	f0 := place("f0", "F0", nil)
	f1 := place("f1", "F1", &f0)
	members := map[string]uuid.UUID{"f0": f0, "f1": f1, "f2": place("f2", "F2", &f1), "alone": place("alone", "F2", nil)}

	for sub, member := range members {
		email := sub + "-" + c + "@pg.test"
		session := p.want(200, p.finish(p.begin(b, c, testRedirect, identity(sub, email, "Name "+sub))))
		if str(session.data, "tenant_user_id") != member.String() {
			t.Fatalf("%s signed in as another member: %s", sub, session.raw)
		}
		me := p.want(200, p.call("GET", "/me", str(session.data, "access_token"), nil))
		if str(me.data, "email") != email || str(me.data, "name") != "Name "+sub || me.data["is_linked"] != (sub != "alone") {
			t.Errorf("%s: profile %s", sub, me.raw)
		}
		if str(me.data, "tenant_code") != c || str(me.data, "tenant_name") == "" {
			t.Errorf("%s: profile without its broker: %s", sub, me.raw)
		}
		// Nobody is told who the upline is.
		if strings.Contains(me.raw, "parent") || (sub != "f1" && strings.Contains(me.raw, f1.String())) {
			t.Errorf("%s: profile reveals the upline: %s", sub, me.raw)
		}
	}
}
