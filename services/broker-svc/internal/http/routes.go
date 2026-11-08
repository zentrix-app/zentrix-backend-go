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

// SetupMiddlewares attaches the server global middleware pipeline.
func SetupMiddlewares(e *echo.Echo, appLogger logger.Logger) {
	e.Use(
		middleware.RequestID(),
		middleware.Logger(appLogger),
		middleware.ErrorLogger(appLogger),
		middleware.Recover(appLogger),
		middleware.Context(),
	)
}

// SetupRoutes registers broker routes. Webhooks are authenticated per broker
// with an HMAC signature (see webhook_auth.go); everything else is admin-only.
func SetupRoutes(e *echo.Echo, handler *BrokerHandler, appLogger logger.Logger, jwtManager *security.JWTManager, webhooks map[string]config.WebhookSource) {
	// Swagger UI documentation
	e.GET("/swagger/*", echoSwagger.WrapHandler)

	// Liveness / readiness probe
	e.GET("/health", handler.HealthCheck)

	// API routes under /api/v1/brokers
	v1 := e.Group("/api/v1")
	brokers := v1.Group("/brokers")
	admin := middleware.RequireAdminToken(jwtManager)

	// Push: broker -> Zentrix, signed per broker.
	brokers.POST("/webhooks/:broker", handler.WebhookIngest, VerifyWebhookSignature(webhooks, time.Now))

	// Admin: daily statement upload / on-demand pull, CSV trades, partner list.
	brokers.POST("/reports/csv", handler.UploadCSVReport, admin)
	brokers.POST("/:broker/statements", handler.UploadStatement, admin)
	brokers.POST("/:broker/statements/pull", handler.PullStatement, admin)
	brokers.GET("/:broker/partners", handler.ListPartners, admin)
}
