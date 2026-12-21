package http

import (
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
)

// SetupRoutes mounts the read-only admin API; every route needs an admin access token.
func SetupRoutes(e *echo.Echo, h *Handler, jwtManager *security.JWTManager) {
	g := e.Group("/api/v1/admin", middleware.RequireAdminToken(jwtManager))
	g.GET("/tenants", h.ListTenants)
	g.GET("/tenants/:id", h.GetTenant)
	g.GET("/members", h.ListMembers)
	g.GET("/trading-accounts/unowned", h.ListUnownedAccounts)
	g.GET("/trades", h.ListTrades)
	g.GET("/withdrawals", h.ListWithdrawals)
	g.GET("/withdrawals/summary", h.WithdrawalSummary)
	g.GET("/statements", h.ListStatements)
	g.GET("/analytics", h.Analytics)
	g.GET("/agents", h.ListAgents)
	g.GET("/activity", h.Activity)
}
