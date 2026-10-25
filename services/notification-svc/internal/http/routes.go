package http

import (
	"github.com/gofiber/fiber/v2"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
)

type Handlers struct {
	NotificationHandler *NotificationHandler
}

func SetupRoutes(app *fiber.App, notifSvc service.NotificationService, provider string, appLogger logger.Logger) {
	app.Use(
		middleware.RequestID(),
		middleware.Logger(appLogger),
		middleware.ErrorLogger(appLogger),
		middleware.Context(),
	)

	handler := NewNotificationHandler(notifSvc, provider, appLogger)

	// Liveness / readiness probe
	app.Get("/health", handler.HealthCheck)

	// Operational and testing APIs under /api/v1/notifications
	api := app.Group("/api/v1/notifications")
	api.Get("/health", handler.HealthCheck)
	api.Post("/test-send", handler.SendTestEmail)
	api.Post("/preview", handler.PreviewTemplate)
}
