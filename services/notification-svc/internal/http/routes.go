package http

import (
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/swagger"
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
// test-send mails an arbitrary address, so an open endpoint is a spam relay.
func SetupRoutes(app *fiber.App, notifSvc service.NotificationService, provider string, appLogger logger.Logger, jwtManager *security.JWTManager) {
	app.Use(
		middleware.RequestID(),
		middleware.Logger(appLogger),
		middleware.ErrorLogger(appLogger),
		middleware.Recover(appLogger),
		middleware.Context(),
	)

	// Swagger UI documentation
	app.Get("/swagger/*", swagger.HandlerDefault)

	handler := NewNotificationHandler(notifSvc, provider, appLogger)

	// Liveness / readiness probe
	app.Get("/health", handler.HealthCheck)

	// Operational and testing APIs under /api/v1/notifications
	api := app.Group("/api/v1/notifications")
	api.Get("/health", handler.HealthCheck)
	admin := middleware.RequireAdminToken(jwtManager)
	api.Post("/test-send", admin, handler.SendTestEmail)
	api.Post("/preview", admin, handler.PreviewTemplate)
}
