package http

import (
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/swagger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	_ "github.com/zentrix-app/zentrix-backend-go/services/broker-svc/docs"
)

type Handlers struct {
	BrokerHandler *BrokerHandler
}

func SetupRoutes(app *fiber.App, handler *BrokerHandler, appLogger logger.Logger) {
	app.Use(
		middleware.RequestID(),
		middleware.Logger(appLogger),
		middleware.ErrorLogger(appLogger),
		middleware.Recover(appLogger),
		middleware.Context(),
	)

	// Swagger UI documentation
	app.Get("/swagger/*", swagger.HandlerDefault)

	// Liveness / readiness probe
	app.Get("/health", handler.HealthCheck)

	// API routes under /api/v1/brokers
	api := app.Group("/api/v1/brokers")
	api.Get("/health", handler.HealthCheck)
	api.Post("/reports/csv", handler.UploadCSVReport)
	api.Post("/webhooks/:broker", handler.WebhookIngest)
}
