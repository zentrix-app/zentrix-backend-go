//go:build pgintegration

package module

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
)

// Goes through New and Mount, so it also fails when a route loses the live access check.
func TestPG_RoutesCheckLiveMembership(t *testing.T) {
	dsn := os.Getenv("NOTIFICATION_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("NOTIFICATION_PG_TEST_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	keys := jwttest.NewPair(t)
	t.Setenv("AUTH_JWT_PUBLIC_KEY", keys.PublicKeyPEM)
	t.Setenv("AUTH_JWT_KEY_ID", jwttest.KeyID)
	t.Setenv("APP_ENV", "development")
	t.Setenv("REDIS_ENABLED", "false")
	m, err := New(WithDatabase(pool), WithLogger(logger.NewNopLogger()))
	if err != nil {
		t.Fatal(err)
	}
	e := echo.New()
	m.Mount(e)

	tenant, member := uuid.New(), uuid.New()
	var uid int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (email) VALUES ($1) RETURNING id`, member.String()+"@pg.test").Scan(&uid); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO tenants (id, code, name) VALUES ($1, $2, 'T')`, tenant, "t"+tenant.String()[:8])
	exec(`INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role) VALUES ($1, $2, $3, $4, 'F2')`, member, tenant, uid, member.String())
	access, err := keys.Signer.GenerateAccessToken(security.UserTokenClaims{UserID: uint(uid), TenantID: tenant, TenantUserID: member, Role: "F2"})
	if err != nil {
		t.Fatal(err)
	}
	check := func(state string, refused int) {
		t.Helper()
		for route, normal := range map[[2]string]int{
			{http.MethodGet, "/api/v1/notifications"}:                                 http.StatusOK,
			{http.MethodPatch, "/api/v1/notifications/" + uuid.NewString() + "/read"}: http.StatusOK,
			{http.MethodPost, "/api/v1/notifications/read-all"}:                       http.StatusOK,
		} {
			want := refused
			if want == 0 {
				want = normal
			}
			req := httptest.NewRequest(route[0], route[1], nil)
			req.Header.Set("Authorization", "Bearer "+access)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)
			if rec.Code != want {
				t.Errorf("%s: %s %s = %d, want %d: %s", state, route[0], route[1], rec.Code, want, rec.Body)
			}
		}
	}

	check("active", 0)
	exec(`UPDATE tenant_users SET status = 'SUSPENDED' WHERE id = $1`, member)
	check("membership suspended", http.StatusForbidden)
	exec(`UPDATE tenant_users SET status = 'ACTIVE' WHERE id = $1`, member)
	exec(`UPDATE users SET status = 'LOCKED' WHERE id = $1`, uid)
	check("user locked", http.StatusForbidden)
	exec(`UPDATE users SET status = 'ACTIVE' WHERE id = $1`, uid)
	exec(`UPDATE tenants SET status = 'SUSPENDED' WHERE id = $1`, tenant)
	check("tenant suspended", http.StatusForbidden)
	exec(`UPDATE tenants SET status = 'ACTIVE', sessions_revoked_at = NOW() WHERE id = $1`, tenant)
	check("sessions revoked", http.StatusUnauthorized)
	exec(`UPDATE tenants SET sessions_revoked_at = NULL WHERE id = $1`, tenant)
	check("active again", 0)
}
