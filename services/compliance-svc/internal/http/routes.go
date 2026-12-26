// Package http serves identity checks and support tickets to members and admins.
package http

import (
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/swaggerdocs"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/useraccess"
	"github.com/zentrix-app/zentrix-backend-go/services/compliance-svc/docs"
)

// SetupRoutes mounts the member routes, which read identity from the token only, and the admin routes, limited to the admin's tenants.
func SetupRoutes(e *echo.Echo, h *Handler, jwtManager *security.JWTManager, db database.DBTX) {
	swaggerdocs.Mount(e, "compliance", docs.Flows)

	member := []echo.MiddlewareFunc{middleware.RequireAuth(jwtManager), useraccess.Middleware(db), requireMember}
	k := e.Group("/api/v1/kyc", member...)
	k.GET("", h.KYCStatus)
	k.POST("", h.SubmitKYC)

	s := e.Group("/api/v1/support/tickets", member...)
	s.GET("", h.MyTickets)
	s.POST("", h.CreateTicket)
	s.GET("/:id", h.MyTicket)
	s.POST("/:id/messages", h.AddMessage)
	s.POST("/:id/close", h.CloseTicket)

	admin := []echo.MiddlewareFunc{middleware.RequireAdminToken(jwtManager), adminaccess.Middleware(db)}
	ak := e.Group("/api/v1/admin/kyc", admin...)
	ak.GET("", h.ListKYC)
	ak.GET("/:tenantUserId", h.GetKYC, h.kycScope)
	ak.GET("/:tenantUserId/documents/:kind", h.GetDocument, h.kycScope)
	ak.POST("/:tenantUserId/approve", h.ApproveKYC, h.kycScope)
	ak.POST("/:tenantUserId/reject", h.RejectKYC, h.kycScope)

	as := e.Group("/api/v1/admin/support/tickets", admin...)
	as.GET("", h.ListTickets)
	as.GET("/:id", h.GetTicket)
	as.POST("/:id/messages", h.Reply)
	as.POST("/:id/close", h.AdminCloseTicket)
}
