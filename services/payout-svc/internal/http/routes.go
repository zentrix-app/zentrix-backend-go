package http

import (
	"net/http"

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

// SetupRoutes registers payout routes; access is useraccess.Callers:
// - Public: /health (unauthenticated)
// - Authenticated: GET /api/v1/payouts/:withdrawal_id (User or Admin token, IDOR-protected)
// - vault-watchdog: GET /api/v1/payouts/service/ledger (Bearer ledgerToken, 404 while it is empty)
// - Admins who see every tenant: GET /api/v1/payouts/hot-wallet/balance (NEEDS_REVIEW is settled in wallet-svc)
func SetupRoutes(e *echo.Echo, payoutSvc service.PayoutService, chainMode, ledgerToken string, appLogger logger.Logger, jwtManager *security.JWTManager, access echo.MiddlewareFunc) {
	e.GET("/swagger/payout", func(c echo.Context) error {
		return c.Redirect(http.StatusMovedPermanently, "/swagger/payout/index.html")
	})
	e.GET("/swagger/payout/*", echoSwagger.EchoWrapHandler(echoSwagger.InstanceName("payout")))

	handler := NewPayoutHandler(payoutSvc, chainMode, ledgerToken, appLogger)

	e.GET("/health", handler.HealthCheck)

	v1 := e.Group("/api/v1")
	payouts := v1.Group("/payouts")

	auth := middleware.RequireAuth(jwtManager)
	admin := middleware.RequireAdminToken(jwtManager)

	payouts.GET("/hot-wallet/balance", handler.GetHotWalletBalance, admin, access)
	payouts.GET("/service/ledger", handler.GetLedger, handler.requireLedgerToken)
	payouts.GET("/:withdrawal_id", handler.GetPayoutStatus, auth, access)
}
