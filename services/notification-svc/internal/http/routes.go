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

// SetupMiddlewares attaches the server global middleware pipeline.
func SetupMiddlewares(e *echo.Echo, log logger.Logger) {
	e.Use(
		middleware.RequestID(),
		middleware.Logger(log),
		middleware.ErrorLogger(log),
		middleware.Recover(log),
		middleware.Context(),
	)
}

// SetupRoutes registers notification routes. test-send and preview are admin-only:
// test-send dispatches emails/alerts to arbitrary addresses/chats (anti-spam protection),
// and preview allows administrative inspection of rendered templates.
func SetupRoutes(e *echo.Echo, notifSvc service.NotificationService, emailProvider string, log logger.Logger, jwtManager *security.JWTManager) {
	// Swagger UI documentation
	e.GET("/swagger/*", echoSwagger.WrapHandler)

	handler := NewNotificationHandler(notifSvc, emailProvider, log)

	// Liveness / readiness probes (Public)
	e.GET("/health", handler.HealthCheck)

	// Operational and testing APIs under /api/v1/notifications
	v1 := e.Group("/api/v1")
	notifications := v1.Group("/notifications")

	admin := middleware.RequireAdminToken(jwtManager)
	notifications.POST("/test-send", handler.SendTestNotification, admin)
	notifications.POST("/preview", handler.PreviewTemplate, admin)
}
