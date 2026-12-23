package adminaccess

import (
	"context"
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

type adminRow struct {
	database.DBTX
	revokedAt *time.Time
}

func (r adminRow) QueryRow(context.Context, string, ...any) pgx.Row { return r }

func (r adminRow) Scan(dest ...any) error {
	*(dest[0].(*string)) = "OPERATOR"
	*(dest[1].(*string)) = statusActive
	*(dest[2].(*bool)) = true
	*(dest[3].(**time.Time)) = r.revokedAt
	*(dest[4].(*[]uuid.UUID)) = nil
	return nil
}

func TestMiddlewareRefusesRevokedTokens(t *testing.T) {
	second := time.Unix(1_800_000_000, 0)
	cutoff := second.Add(400 * time.Millisecond)
	for name, tc := range map[string]struct {
		iat     time.Time
		revoked *time.Time
		want    int
	}{
		"never revoked":         {second, nil, http.StatusOK},
		"no iat, never revoked": {time.Time{}, nil, http.StatusUnauthorized},
		"no iat, revoked":       {time.Time{}, &cutoff, http.StatusUnauthorized},
		"before the cut-off":    {second.Add(-time.Second), &cutoff, http.StatusUnauthorized},
		"same second":           {second, &cutoff, http.StatusUnauthorized},
		"next second":           {second.Add(time.Second), &cutoff, http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/", nil), rec)
			c.Set(middleware.LocalsCaller, &security.CallerClaims{IsAdmin: true, AdminID: uuid.NewString(), IssuedAt: tc.iat})
			h := Middleware(adminRow{revokedAt: tc.revoked})(func(c echo.Context) error {
				require.NotNil(t, From(c))
				return c.NoContent(http.StatusOK)
			})
			require.NoError(t, h(c))
			require.Equal(t, tc.want, rec.Code)
		})
	}
	require.True(t, (*Access)(nil).TokenRevoked(second))
}
