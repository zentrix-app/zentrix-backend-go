package http

import (
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/swaggerdocs"
	"github.com/zentrix-app/zentrix-backend-go/services/admin-svc/docs"
)

// SetupRoutes mounts the admin API; every route needs an admin token and loads the admin's live scope from db.
func SetupRoutes(e *echo.Echo, h *Handler, jwtManager *security.JWTManager, db database.DBTX) {
	swaggerdocs.Mount(e, "admin", docs.Flows)

	g := e.Group("/api/v1/admin", middleware.RequireAdminToken(jwtManager), adminaccess.Middleware(db))
	g.GET("/tenants", h.ListTenants)
	g.GET("/tenants/:id", h.GetTenant)
	g.GET("/tenants/:id/broker-tree", h.BrokerTree)
	g.GET("/members", h.ListMembers)
	g.GET("/trading-accounts/unowned", h.ListUnownedAccounts)
	g.GET("/trades", h.ListTrades)
	g.GET("/withdrawals", h.ListWithdrawals)
	g.GET("/withdrawals/summary", h.WithdrawalSummary)
	g.GET("/statements", h.ListStatements)
	g.GET("/analytics", h.Analytics)
	g.GET("/agents", h.ListAgents)
	g.GET("/activity", h.Activity)

	g.GET("/settlements", h.ListSettlements)
	g.GET("/receivables", h.ListReceivables)
	g.GET("/settlement-automation", h.SettlementAutomation)
	g.GET("/deposits", h.ListDeposits)
	g.GET("/reconciliation", h.Reconciliation)
	g.GET("/ingest-failures", h.ListIngestFailures)
	g.GET("/notices", h.ListNotices)

	g.GET("/audit-logs", h.ListAuditLogs)
	g.GET("/plans", h.ListPlans)
	g.GET("/subscriptions", h.ListSubscriptions)
	g.GET("/usage", h.ListUsage)
	g.GET("/invoices", h.ListInvoices)
	g.GET("/invoices/:id", h.GetInvoice)
	g.GET("/feature-flags", h.ListFlags)

	super := adminaccess.RequireSuperAdmin()
	g.GET("/system", h.System, super)
	g.GET("/solvency", h.Solvency, super)
	g.GET("/platform-fees", h.PlatformFees, super)
	g.GET("/platform-wallet", h.PlatformWallet, super)
	g.GET("/platform-wallet/ledger", h.ListPlatformLedger, super)
	g.GET("/platform-wallet/transfers", h.ListPlatformTransfers, super)
	g.POST("/plans", h.CreatePlan, super)
	g.PATCH("/plans/:id", h.UpdatePlan, super)
	g.DELETE("/plans/:id", h.DeletePlan, super)
	g.PUT("/subscriptions/:tenantId", h.PutSubscription, super)
	g.DELETE("/subscriptions/:tenantId", h.DeleteSubscription, super)
	g.GET("/billing/overview", h.BillingOverview, super)
	g.POST("/invoices/generate", h.GenerateInvoices, super)
	g.POST("/invoices/:id/send", h.SendInvoice, super)
	g.POST("/invoices/:id/void", h.VoidInvoice, super)
	g.POST("/invoices/:id/payments", h.AddPayment, super)
	g.PATCH("/feature-flags/:key", h.PatchFlag, super)
	g.PUT("/feature-flags/:key/overrides/:tenantId", h.PutFlagOverride, super)
	g.DELETE("/feature-flags/:key/overrides/:tenantId", h.DeleteFlagOverride, super)
}
