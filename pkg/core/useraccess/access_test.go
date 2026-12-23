package useraccess

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
)

type memberRow struct {
	database.DBTX
	member, user, tenant string
	revokedAt            *time.Time
	err                  error
}

func (r memberRow) QueryRow(context.Context, string, ...any) pgx.Row { return r }

func (r memberRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*(dest[0].(*string)), *(dest[1].(*string)), *(dest[2].(*string)) = r.member, r.user, r.tenant
	*(dest[3].(**time.Time)) = r.revokedAt
	return nil
}

func TestMiddleware(t *testing.T) {
	second := time.Unix(1_800_000_000, 0)
	cutoff := second.Add(400 * time.Millisecond)
	user := func(iat time.Time) *security.CallerClaims {
		return &security.CallerClaims{UserID: 1, TenantID: uuid.New(), TenantUserID: uuid.New(), IssuedAt: iat}
	}
	const on, off = "ACTIVE", "SUSPENDED"
	for name, tc := range map[string]struct {
		caller *security.CallerClaims
		row    memberRow
		want   int
	}{
		"active":                 {user(second), memberRow{member: on, user: on, tenant: on}, 200},
		"no caller":              {nil, memberRow{member: on, user: on, tenant: on}, 401},
		"admin passes unchecked": {&security.CallerClaims{IsAdmin: true}, memberRow{err: errors.New("must not be queried")}, 200},
		"no membership":          {user(second), memberRow{err: pgx.ErrNoRows}, 401},
		"database down":          {user(second), memberRow{err: errors.New("down")}, 500},
		"membership suspended":   {user(second), memberRow{member: off, user: on, tenant: on}, 403},
		"user locked":            {user(second), memberRow{member: on, user: "LOCKED", tenant: on}, 403},
		"tenant suspended":       {user(second), memberRow{member: on, user: on, tenant: off}, 403},
		"before the cut-off":     {user(second.Add(-time.Second)), memberRow{member: on, user: on, tenant: on, revokedAt: &cutoff}, 401},
		"cut-off second":         {user(second), memberRow{member: on, user: on, tenant: on, revokedAt: &cutoff}, 401},
		"next second":            {user(second.Add(time.Second)), memberRow{member: on, user: on, tenant: on, revokedAt: &cutoff}, 200},
		"no iat":                 {user(time.Time{}), memberRow{member: on, user: on, tenant: on}, 401},
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/", nil), rec)
			if tc.caller != nil {
				c.Set(middleware.LocalsCaller, tc.caller)
			}
			reached := false
			h := Middleware(tc.row)(func(c echo.Context) error { reached = true; return c.NoContent(200) })
			require.NoError(t, h(c))
			require.Equal(t, tc.want, rec.Code)
			require.Equal(t, tc.want == 200, reached)
		})
	}
}
