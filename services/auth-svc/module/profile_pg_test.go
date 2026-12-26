//go:build pgintegration

package module

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
)

func TestPG_ProfileShowsOnlyTheCodeTheMemberTyped(t *testing.T) {
	p := newPGEnv(t, "local")
	admin, _ := p.admin("SUPER_ADMIN")
	tenant, run := uuid.New(), code()
	p.exec(`INSERT INTO tenants (id, code, name, status) VALUES ($1, $2, $2, 'ACTIVE')`, tenant, run)
	type member struct {
		id   uuid.UUID
		user int64
		role string
	}
	add := func(name, role string, parent *uuid.UUID, ref any) member {
		t.Helper()
		m := member{id: uuid.New(), role: role}
		p.scan(&m.user, `INSERT INTO users (email) VALUES ($1) RETURNING id`, name+run+"@pg.test")
		p.exec(`INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role, parent_tenant_user_id, referral_code, linked_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, NOW() - INTERVAL '1 day')`, m.id, tenant, m.user, name, role, parent, ref)
		return m
	}
	f0 := add("f0", "F0", nil, "OLD0"+run)
	from, to := add("from", "F1", &f0.id, "FROM"+run), add("to", "F1", &f0.id, "TO"+run)
	moved, stays := add("moved", "F2", &from.id, nil), add("stays", "F2", &to.id, nil)

	profile := func(m member) reply {
		t.Helper()
		tok, err := p.mod.jwtManager.GenerateAccessToken(security.UserTokenClaims{UserID: uint(m.user), TenantID: tenant, TenantUserID: m.id, Role: m.role})
		if err != nil {
			t.Fatal(err)
		}
		return p.want(200, p.call("GET", "/me", tok, nil))
	}
	shows := func(m member, want string) {
		t.Helper()
		if got := str(profile(m).data, "parent_referral_code"); got != want {
			t.Errorf("parent code = %q, want %q", got, want)
		}
	}
	hides := func(m member) {
		t.Helper()
		r := profile(m)
		if _, ok := r.data["parent_referral_code"]; ok || strings.Contains(r.raw, "TO"+run) || strings.Contains(r.raw, "NEW0"+run) {
			t.Errorf("profile reveals the new upline: %s", r.raw)
		}
		if r.data["is_linked"] != true {
			t.Errorf("a moved member looks unlinked: %s", r.raw)
		}
	}
	shows(moved, "FROM"+run)
	shows(from, "OLD0"+run)

	// What wallet-svc writes for move-branch and replace-f0
	history := func(m member) {
		t.Helper()
		p.exec(`INSERT INTO tree_history (tenant_id, tenant_user_id, role, parent_tenant_user_id, effective_from, effective_to, reason, changed_by)
			SELECT tenant_id, id, role, parent_tenant_user_id, linked_at, NOW(), 'test', $2 FROM tenant_users WHERE id = $1`, m.id, admin)
	}
	history(moved)
	p.exec(`UPDATE tenant_users SET parent_tenant_user_id = $2, linked_at = NOW() WHERE id = $1`, moved.id, to.id)
	hides(moved)
	shows(stays, "TO"+run)

	for _, m := range []member{f0, from, to} {
		history(m)
	}
	p.exec(`UPDATE tenant_users SET role = 'F2', referral_code = NULL, linked_at = NULL WHERE id = $1`, f0.id)
	next := add("next", "F0", nil, "NEW0"+run)
	p.exec(`UPDATE tenant_users SET parent_tenant_user_id = $2 WHERE id = ANY($1)`, []uuid.UUID{from.id, to.id}, next.id)
	hides(from)
	shows(stays, "TO"+run) // their own F1 did not change
}
