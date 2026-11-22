package http

import (
	"net/http"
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
	e.GET("/swagger/*", echoSwagger.EchoWrapHandler(echoSwagger.InstanceName("broker")))
	e.GET("/swagger/broker", func(c echo.Context) error {
		return c.Redirect(http.StatusMovedPermanently, "/swagger/broker/index.html")
	})
	e.GET("/swagger/broker/*", echoSwagger.EchoWrapHandler(echoSwagger.InstanceName("broker")))

	e.GET("/health", handler.HealthCheck)

	v1 := e.Group("/api/v1")
	brokers := v1.Group("/brokers")
	admin := middleware.RequireAdminToken(jwtManager)

	brokers.GET("", handler.ListBrokers)
	brokers.GET("/", handler.ListBrokers)
	brokers.POST("/webhooks/:broker", handler.WebhookIngest, VerifyWebhookSignature(webhooks, time.Now))

	brokers.POST("/reports/csv", handler.UploadCSVReport, admin)
	brokers.POST("/:broker/statements", handler.UploadStatement, admin)
	brokers.POST("/:broker/statements/pull", handler.PullStatement, admin)
	brokers.GET("/:broker/partners", handler.ListPartners, admin)
}
