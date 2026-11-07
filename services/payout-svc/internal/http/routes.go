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

// SetupRoutes registers payout routes:
// - Public: /health, /api/v1/health, /api/v1/payouts/health (unauthenticated)
// - Authenticated: GET /api/v1/payouts/:withdrawal_id (User or Admin token, IDOR-protected)
// - Admin-only: GET /api/v1/payouts/hot-wallet/balance, POST /api/v1/payouts/:withdrawal_id/retry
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

	auth := middleware.RequireAuth(jwtManager)
	admin := middleware.RequireAdminToken(jwtManager)

	api.GET("/hot-wallet/balance", handler.GetHotWalletBalance, admin)
	api.GET("/:withdrawal_id", handler.GetPayoutStatus, auth)
	api.POST("/:withdrawal_id/retry", handler.RetryPayout, admin)
}
