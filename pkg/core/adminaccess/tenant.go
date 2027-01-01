package adminaccess

import "net/http"

// tenantRoutes is everything a TENANT account may call, by route pattern. A new route is closed to it until listed here,
// and each listed handler still has to apply TenantFilter or CanAccessTenant.
var tenantRoutes = map[string]bool{
	http.MethodGet + " /api/v1/auth/admin/me":                  true,
	http.MethodPost + " /api/v1/auth/admin/me/password":        true,
	http.MethodGet + " /api/v1/admin/tenants":                  true,
	http.MethodGet + " /api/v1/admin/tenants/:id":              true,
	http.MethodGet + " /api/v1/admin/tenants/:id/broker-tree":  true,
	http.MethodGet + " /api/v1/admin/members":                  true,
	http.MethodGet + " /api/v1/admin/trading-accounts/unowned": true,
	http.MethodGet + " /api/v1/admin/trades":                   true,
	http.MethodGet + " /api/v1/admin/withdrawals":              true,
	http.MethodGet + " /api/v1/admin/withdrawals/summary":      true,
	http.MethodGet + " /api/v1/admin/statements":               true,
	http.MethodGet + " /api/v1/admin/analytics":                true,
	http.MethodGet + " /api/v1/admin/agents":                   true,
	http.MethodGet + " /api/v1/admin/activity":                 true,
	http.MethodGet + " /api/v1/admin/usage":                    true,
	http.MethodGet + " /api/v1/admin/subscriptions":            true,
	http.MethodGet + " /api/v1/admin/plans":                    true,
	http.MethodGet + " /api/v1/admin/invoices":                 true,
	http.MethodGet + " /api/v1/admin/invoices/:id":             true,
	http.MethodGet + " /api/v1/admin/notices":                  true,
	http.MethodGet + " /api/v1/admin/settlements":              true,
	http.MethodGet + " /api/v1/admin/receivables":              true,
	http.MethodGet + " /api/v1/admin/settlement-automation":    true,
	http.MethodGet + " /api/v1/admin/deposits":                 true,
	http.MethodGet + " /api/v1/admin/reconciliation":           true,
	http.MethodGet + " /api/v1/admin/ingest-failures":          true,
	http.MethodGet + " /api/v1/brokers/:broker/submissions":    true,
	http.MethodPost + " /api/v1/brokers/:broker/submissions":   true,
}

// MayCall reports whether the admin's role may reach the route at all; scope is checked by the handler.
func (a *Access) MayCall(method, pattern string) bool {
	return a != nil && (!a.IsTenant() || tenantRoutes[method+" "+pattern])
}
