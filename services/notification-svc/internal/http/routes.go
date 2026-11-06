package http

import (
	"github.com/labstack/echo/v4"
	echoSwagger "github.com/swaggo/echo-swagger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	_ "github.com/zentrix-app/zentrix-backend-go/services/notification-svc/docs"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
)

type Handlers struct {
	NotificationHandler *NotificationHandler
}

// SetupRoutes registers notification routes. test-send and preview are admin-only:
// test-send dispatches emails/alerts to arbitrary addresses/chats (anti-spam protection),
// and preview allows administrative inspection of rendered templates.
func SetupRoutes(e *echo.Echo, notifSvc service.NotificationService, emailProvider string, log logger.Logger, jwtManager *security.JWTManager) {
	e.Use(
		middleware.RequestID(),
		middleware.Logger(log),
		middleware.ErrorLogger(log),
		middleware.Recover(log),
		middleware.Context(),
	)

	// Swagger UI documentation
	e.GET("/swagger/*", echoSwagger.WrapHandler)

	handler := NewNotificationHandler(notifSvc, emailProvider, log)

	// Liveness / readiness probes (Public)
	e.GET("/health", handler.HealthCheck)
	e.GET("/api/v1/health", handler.HealthCheck)

	// Operational and testing APIs under /api/v1/notifications
	api := e.Group("/api/v1/notifications")
	api.GET("/health", handler.HealthCheck)

	admin := middleware.RequireAdminToken(jwtManager)
	api.POST("/test-send", handler.SendTestNotification, admin)
	api.POST("/preview", handler.PreviewTemplate, admin)
}
