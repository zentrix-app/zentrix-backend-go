package http

import (
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/swagger"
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
func SetupRoutes(app *fiber.App, payoutSvc service.PayoutService, chainMode string, appLogger logger.Logger, jwtManager *security.JWTManager) {
	app.Use(
		middleware.RequestID(),
		middleware.Logger(appLogger),
		middleware.ErrorLogger(appLogger),
		middleware.Recover(appLogger),
		middleware.Context(),
	)

	// Swagger UI documentation
	app.Get("/swagger/*", swagger.HandlerDefault)

	handler := NewPayoutHandler(payoutSvc, chainMode, appLogger)

	// Liveness / readiness probes
	app.Get("/health", handler.HealthCheck)

	// Operational and status APIs under /api/v1/payouts
	api := app.Group("/api/v1/payouts")
	api.Get("/health", handler.HealthCheck)
	admin := middleware.RequireAdminToken(jwtManager)
	api.Get("/hot-wallet/balance", admin, handler.GetHotWalletBalance)
	api.Get("/:withdrawal_id", admin, handler.GetPayoutStatus)
	api.Post("/:withdrawal_id/retry", admin, handler.RetryPayout)
}
