package http

import (
	"github.com/labstack/echo/v4"
	echoSwagger "github.com/swaggo/echo-swagger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	_ "github.com/zentrix-app/zentrix-backend-go/services/payout-svc/docs"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/service"
)

type Handlers struct {
	PayoutHandler *PayoutHandler
}

// SetupRoutes registers payout routes. Everything except health is admin-only:
// the hot wallet balance and retrying a payout must never be reachable by users
// or by anything else on the internal network without an admin token.
func SetupRoutes(e *echo.Echo, payoutSvc service.PayoutService, chainMode string, appLogger logger.Logger, jwtManager *security.JWTManager) {
	e.Use(
		middleware.RequestID(),
		middleware.Logger(appLogger),
		middleware.ErrorLogger(appLogger),
		middleware.Recover(appLogger),
		middleware.Context(),
	)

	// Swagger UI documentation
	e.GET("/swagger/*", echoSwagger.WrapHandler)

	handler := NewPayoutHandler(payoutSvc, chainMode, appLogger)

	// Liveness / readiness probes
	e.GET("/health", handler.HealthCheck)
	e.GET("/api/v1/health", handler.HealthCheck)

	// Operational and status APIs under /api/v1/payouts
	api := e.Group("/api/v1/payouts")
	api.GET("/health", handler.HealthCheck)
	admin := middleware.RequireAdminToken(jwtManager)
	api.GET("/hot-wallet/balance", handler.GetHotWalletBalance, admin)
	api.GET("/:withdrawal_id", handler.GetPayoutStatus, admin)
	api.POST("/:withdrawal_id/retry", handler.RetryPayout, admin)
}
