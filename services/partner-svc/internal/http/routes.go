// Package http serves the partner admin API and the read-only API for brokers' own systems.
package http

import (
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/swaggerdocs"
	"github.com/zentrix-app/zentrix-backend-go/services/partner-svc/docs"
)

// SetupRoutes mounts the super admin routes and the API-key routes; the latter take the tenant only from the key.
func SetupRoutes(e *echo.Echo, h *Handler, jwtManager *security.JWTManager, db database.DBTX) {
	swaggerdocs.Mount(e, "partner", docs.Flows)

	a := e.Group("/api/v1/admin/partner/:tenantId", middleware.RequireAdminToken(jwtManager), adminaccess.Middleware(db), adminaccess.RequireSuperAdmin())
	a.GET("/keys", h.ListKeys)
	a.POST("/keys", h.CreateKey)
	a.DELETE("/keys/:id", h.RevokeKey)
	a.GET("/webhooks", h.ListWebhooks)
	a.POST("/webhooks", h.CreateWebhook)
	a.PATCH("/webhooks/:id", h.UpdateWebhook)
	a.DELETE("/webhooks/:id", h.DeleteWebhook)
	a.POST("/webhooks/:id/rotate-secret", h.RotateWebhookSecret)
	a.POST("/webhooks/:id/test", h.TestWebhook)
	a.GET("/deliveries", h.ListDeliveries)
	a.POST("/deliveries/:id/retry", h.RetryDelivery)

	p := e.Group("/api/v1/partner", h.requireKey)
	p.GET("/trades", h.Trades, requireScope(ScopeTrades))
	p.GET("/members", h.Members, requireScope(ScopeMembers))
	p.GET("/commissions", h.Commissions, requireScope(ScopeCommissions))
	p.GET("/withdrawals", h.Withdrawals, requireScope(ScopeWithdrawals))
}
