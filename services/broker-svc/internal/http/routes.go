package http

import (
	"time"

	"github.com/labstack/echo/v4"
	echoSwagger "github.com/swaggo/echo-swagger"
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
func SetupRoutes(e *echo.Echo, handler *BrokerHandler, appLogger logger.Logger, jwtManager *security.JWTManager, webhooks map[string]config.WebhookSource) {
	e.Use(
		middleware.RequestID(),
		middleware.Logger(appLogger),
		middleware.ErrorLogger(appLogger),
		middleware.Recover(appLogger),
		middleware.Context(),
	)

	// Swagger UI documentation
	e.GET("/swagger/*", echoSwagger.WrapHandler)

	// Liveness / readiness probe
	e.GET("/health", handler.HealthCheck)
	e.GET("/api/v1/health", handler.HealthCheck)

	// API routes under /api/v1/brokers
	api := e.Group("/api/v1/brokers")
	api.GET("/health", handler.HealthCheck)
	admin := middleware.RequireAdminToken(jwtManager)

	// Push: broker -> Zentrix, signed per broker.
	api.POST("/webhooks/:broker", handler.WebhookIngest, VerifyWebhookSignature(webhooks, time.Now))

	// Admin: daily statement upload / on-demand pull, CSV trades, partner list.
	api.POST("/reports/csv", handler.UploadCSVReport, admin)
	api.POST("/:broker/statements", handler.UploadStatement, admin)
	api.POST("/:broker/statements/pull", handler.PullStatement, admin)
	api.GET("/:broker/partners", handler.ListPartners, admin)
}
