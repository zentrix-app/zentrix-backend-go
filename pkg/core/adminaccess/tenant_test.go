package adminaccess

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestTenantRoleIsClosedByDefault(t *testing.T) {
	own := uuid.New()
	tenant := &Access{Role: RoleTenant, TenantIDs: []uuid.UUID{own}}
	require.True(t, tenant.MayCall(http.MethodGet, "/api/v1/admin/trades"))
	for _, r := range [][2]string{
		{http.MethodPost, "/api/v1/wallet/withdrawals/:id/approve"},
		{http.MethodGet, "/api/v1/admin/audit-logs"},
		{http.MethodPost, "/api/v1/admin/trades"},
		{http.MethodGet, "/api/v1/some/new/route"},
	} {
		require.False(t, tenant.MayCall(r[0], r[1]), r)
		require.True(t, (&Access{Role: RoleOperator}).MayCall(r[0], r[1]), r)
	}
	require.False(t, (*Access)(nil).MayCall(http.MethodGet, "/api/v1/admin/trades"))

	// A stray all_tenants never widens a broker's account.
	wide := &Access{Role: RoleTenant, AllTenants: true, TenantIDs: []uuid.UUID{own}}
	require.False(t, wide.CanAccessTenant(uuid.New()))
	require.Equal(t, []uuid.UUID{own}, wide.TenantFilter())
}
