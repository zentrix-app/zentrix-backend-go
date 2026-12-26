//go:build pgintegration

package main

import (
	"context"
	"crypto/sha256"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
)

// Every route is called as a member, an operator without tenants and a super admin; ids in the calls belong to a stranger.
// SERVER_PG_TEST_DSN=postgres://... go test -tags pgintegration . (database migrated with cmd/migrate)
func TestPG_AccessPolicy(t *testing.T) {
	dsn := os.Getenv("SERVER_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("SERVER_PG_TEST_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	e, signer := fullServer(t, pool)

	type member struct {
		tenant, id uuid.UUID
		user       int64
	}
	newMember := func() (m member) {
		t.Helper()
		m.tenant, m.id = uuid.New(), uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO tenants (id, code, name) VALUES ($1, $2, 'Access test')`, m.tenant, "acc-"+m.tenant.String()); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `INSERT INTO users (email) VALUES ($1) RETURNING id`, m.id.String()+"@access.test").Scan(&m.user); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role, tree_path) VALUES ($1, $2, $3, $4, 'F2', $5)`,
			m.id, m.tenant, m.user, m.id.String(), "/"+m.id.String()+"/"); err != nil {
			t.Fatal(err)
		}
		return m
	}
	me, stranger := newMember(), newMember()
	memberToken, err := signer.GenerateAccessToken(security.UserTokenClaims{UserID: uint(me.user), TenantID: me.tenant, TenantUserID: me.id, Role: "F0"})
	if err != nil {
		t.Fatal(err)
	}
	newAdmin := func(role string) string {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO admins (id, email, password_hash, role, all_tenants, name) VALUES ($1, $2, 'x', $3, FALSE, 'Access test')`,
			id, id.String()+"@access.test", role); err != nil {
			t.Fatal(err)
		}
		// The token claims the highest role: the database must decide.
		token, err := signer.GenerateAdminAccessToken(id.String(), "SUPER_ADMIN")
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	operator, super := newAdmin("OPERATOR"), newAdmin("SUPER_ADMIN")
	brokerAccount, brokerAccess := newAdmin(adminaccess.RoleTenant), &adminaccess.Access{Role: adminaccess.RoleTenant}
	newKey := func(scopes ...string) string {
		t.Helper()
		key := "zx_live_" + strings.ReplaceAll(uuid.NewString()+uuid.NewString(), "-", "")
		hash := sha256.Sum256([]byte(key))
		if _, err := pool.Exec(ctx, `INSERT INTO partner_api_keys (tenant_id, name, prefix, key_hash, scopes, created_by)
			SELECT $1, 'Access test', 'zx_live_', $2, $3, id FROM admins LIMIT 1`, me.tenant, hash[:], scopes); err != nil {
			t.Fatal(err)
		}
		return key
	}
	partner, noScope := newKey("trades:read", "members:read", "commissions:read", "withdrawals:read"), newKey("none")

	fill := strings.NewReplacer(
		":tenantId", stranger.tenant.String(), ":tenantUserId", stranger.id.String(), ":parentTenantUserId", stranger.id.String(),
		":f0Id", stranger.id.String(), ":f1Id", stranger.id.String(), ":withdrawal_id", uuid.NewString(), ":id", uuid.NewString(),
		":ticket", "no-such-ticket", ":key", "NO_SUCH_KEY",
	)
	body := `{"tenant_id":"` + stranger.tenant.String() + `","tenant_user_id":"` + stranger.id.String() + `","f0_tenant_user_id":"` + stranger.id.String() +
		`","f1_tenant_user_id":"` + stranger.id.String() + `","user_id":1,"external_uuid":"x"}`

	policy := readPolicy(t)
	allowed := func(code int) bool { return code != 401 && code != 403 && code < 500 }
	expect := func(key, who, token string, ok func(int) bool, want string) {
		t.Helper()
		if got := send(e, key, token, body, fill); !ok(got) {
			t.Errorf("%s as %s: %d, want %s", key, who, got, want)
		}
	}
	is := func(want int) func(int) bool { return func(got int) bool { return got == want } }

	for _, key := range routeKeys(e) {
		level := policy[key]
		// A broker's own account reaches its short list of routes and nothing else, whatever the route's level.
		if method, path, _ := strings.Cut(key, " "); level != accessPublic && level != accessInternal && !brokerAccess.MayCall(method, path) {
			expect(key, "broker account", brokerAccount, func(got int) bool { return got == 401 || got == 403 }, "a refusal")
		}
		namesStranger := strings.Contains(key, ":tenantId/") || level == accessMemberSuper
		switch level {
		case accessPublic, accessInternal:
		case accessService:
			for who, token := range map[string]string{"member": memberToken, "operator": operator, "super admin": super} {
				expect(key, who, token, is(401), "401")
			}
			expect(key, "broker", testServiceToken, allowed, "to pass")
		case accessPartnerKey:
			for who, token := range map[string]string{"member": memberToken, "operator": operator, "super admin": super} {
				expect(key, who, token, is(401), "401")
			}
			expect(key, "key without the scope", noScope, is(403), "403")
			expect(key, "key with the scope", partner, allowed, "to pass")
		case accessSuper:
			expect(key, "member", memberToken, is(403), "403")
			expect(key, "operator", operator, is(403), "403")
			expect(key, "super admin", super, allowed, "to pass")
		case accessAdmin:
			expect(key, "member", memberToken, is(403), "403")
			if strings.Contains(key, ":tenantId/") {
				expect(key, "operator without the tenant", operator, is(403), "403")
			}
			expect(key, "super admin", super, allowed, "to pass")
		case accessMember:
			refused := func(got int) bool { return got == 401 || got == 403 }
			expect(key, "API key", partner, refused, "a refusal")
			expect(key, "operator", operator, refused, "a refusal")
			expect(key, "super admin", super, refused, "a refusal")
		case accessMemberSuper, accessSignedIn:
			if level == accessMemberSuper {
				expect(key, "operator", operator, is(403), "403")
			}
			if namesStranger {
				expect(key, "member naming a stranger", memberToken, is(403), "403")
				if level == accessSignedIn {
					expect(key, "operator without the tenant", operator, is(403), "403")
				}
			} else {
				expect(key, "member", memberToken, allowed, "to pass")
			}
		default:
			t.Errorf("%s has unknown access level %q", key, level)
		}
	}
}
