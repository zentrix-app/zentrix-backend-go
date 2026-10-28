package http

import (
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/swagger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	_ "github.com/zentrix-app/zentrix-backend-go/services/broker-svc/docs"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/config"
)

type Handlers struct {
	BrokerHandler *BrokerHandler
}

// SetupRoutes registers broker routes. Webhooks are authenticated per broker
// with an HMAC signature (see webhook_auth.go); everything else is admin-only.
func SetupRoutes(app *fiber.App, handler *BrokerHandler, appLogger logger.Logger, jwtManager *security.JWTManager, webhooks map[string]config.WebhookSource) {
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
	admin := middleware.RequireAdminToken(jwtManager)

	// Push: broker -> Zentrix, signed per broker.
	api.Post("/webhooks/:broker", VerifyWebhookSignature(webhooks, time.Now), handler.WebhookIngest)

	// Admin: daily statement upload / on-demand pull, CSV trades, partner list.
	api.Post("/reports/csv", admin, handler.UploadCSVReport)
	api.Post("/:broker/statements", admin, handler.UploadStatement)
	api.Post("/:broker/statements/pull", admin, handler.PullStatement)
	api.Get("/:broker/partners", admin, handler.ListPartners)
}
