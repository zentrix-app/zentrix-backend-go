package adminaccess

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
)

func TestAccessScope(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	scoped := &Access{Role: "OPERATOR", TenantIDs: []uuid.UUID{a}}
	require.True(t, scoped.CanAccessTenant(a))
	require.False(t, scoped.CanAccessTenant(b))
	require.Equal(t, []uuid.UUID{a}, scoped.TenantFilter())

	require.True(t, (&Access{Role: RoleSuperAdmin}).CanAccessTenant(b))
	require.Nil(t, (&Access{Role: "OPERATOR", AllTenants: true}).TenantFilter())

	// No grant and no access must both mean "nothing", never "everything".
	for _, none := range []*Access{nil, {Role: "OPERATOR"}} {
		require.False(t, none.CanAccessTenant(a))
		require.NotNil(t, none.TenantFilter())
		require.Empty(t, none.TenantFilter())
	}
}

func TestTenantMayNotCallThePlatformFeeRoutes(t *testing.T) {
	broker := &Access{Role: RoleTenant}
	require.True(t, broker.MayCall(http.MethodGet, "/api/v1/admin/settlements"))
	for _, path := range []string{"/platform-fees", "/platform-wallet", "/platform-wallet/ledger", "/platform-wallet/transfers"} {
		require.False(t, broker.MayCall(http.MethodGet, "/api/v1/admin"+path), path)
	}
}

func TestRequireSuperAdmin(t *testing.T) {
	for name, tc := range map[string]struct {
		access *Access
		want   int
	}{
		"not loaded": {nil, http.StatusForbidden},
		"operator":   {&Access{Role: "OPERATOR", AllTenants: true}, http.StatusForbidden},
		"super":      {&Access{Role: RoleSuperAdmin}, http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/", nil), rec)
			if tc.access != nil {
				Set(c, tc.access)
			}
			h := RequireSuperAdmin()(func(c echo.Context) error { return c.NoContent(http.StatusOK) })
			require.NoError(t, h(c))
			require.Equal(t, tc.want, rec.Code)
		})
	}
}
