package http

import (
	"net/http"

	"github.com/labstack/echo/v4"
	echoSwagger "github.com/swaggo/echo-swagger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	_ "github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/docs"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	mw "github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/middleware"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

type Handlers struct {
	TradeHandler        *TradeHandler
	TradeQueryHandler   *TradeQueryHandler
	TreeHandler         *TreeHandler
	AgreementHandler    *AgreementHandler
	WalletHandler       *WalletHandler
	WithdrawalHandler   *WithdrawalHandler
	AutoWithdrawHandler *AutoWithdrawHandler
}

func SetupRoutes(
	e *echo.Echo,
	h Handlers,
	metrics *telemetry.Metrics,
	jwtManager *security.JWTManager,
	tenantUserRepo repository.TenantUserRepository,
) {
	e.GET("/swagger/wallet", func(c echo.Context) error {
		return c.Redirect(http.StatusMovedPermanently, "/swagger/wallet/index.html")
	})
	e.GET("/swagger/wallet/*", echoSwagger.EchoWrapHandler(echoSwagger.InstanceName("wallet")))
	e.GET("/health", healthCheck)
	if metrics != nil {
		e.GET("/metrics", metrics.Handler)
	}

	v1 := e.Group("/api/v1")
	wallet := v1.Group("/wallet")
	wallet.Use(mw.AuthMiddleware(jwtManager))

	wallet.POST("/trades/ingest", h.TradeHandler.IngestTrade, mw.RequireAdmin())
	wallet.POST("/trades/clawback", h.TradeHandler.IngestClawback, mw.RequireAdmin())

	wallet.POST("/tree/f0", h.TreeHandler.CreateF0, mw.RequireAdmin())
	wallet.POST("/tree/register-trader", h.TreeHandler.RegisterTrader, mw.ValidateRegisterTrader(tenantUserRepo))
	wallet.POST("/tree/link", h.TreeHandler.LinkReferral, mw.ValidateTenantUserBody(tenantUserRepo, "tenant_user_id"))
	wallet.GET("/tree/me", h.TreeHandler.GetMyNode)
	wallet.GET("/tree/:tenantId/:tenantUserId", h.TreeHandler.GetDownline, mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"))

	wallet.POST("/agreements/r1", h.AgreementHandler.SetR1, mw.ValidateTenantUserBody(tenantUserRepo, "f0_tenant_user_id"))
	wallet.POST("/agreements/r2", h.AgreementHandler.SetR2, mw.ValidateTenantUserBody(tenantUserRepo, "f1_tenant_user_id"))
	wallet.GET("/agreements/r1/:tenantId/:f0Id/:f1Id", h.AgreementHandler.GetCurrentR1, mw.ValidateAgreementViewer(tenantUserRepo))
	wallet.GET("/agreements/r2/:tenantId/:f1Id", h.AgreementHandler.GetCurrentR2, mw.ValidateAgreementViewer(tenantUserRepo))
	wallet.GET("/agreements/history/:tenantId/:parentTenantUserId", h.AgreementHandler.ListHistory, mw.ValidateTenantUserParam(tenantUserRepo, "parentTenantUserId"))

	wallet.GET("/balances/:tenantId/:tenantUserId", h.WalletHandler.GetBalance, mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"))
	wallet.POST("/payout-wallets", h.WalletHandler.RegisterPayoutWallet, mw.ValidateTenantUserBody(tenantUserRepo, "tenant_user_id"))
	wallet.POST("/payout-wallets/verify-otp", h.WalletHandler.VerifyPayoutWalletOtp, mw.ValidateTenantUserBody(tenantUserRepo, "tenant_user_id"))
	wallet.GET("/payout-wallets/:tenantId/:tenantUserId", h.WalletHandler.ListPayoutWallets, mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"))

	wallet.GET("/withdrawals", h.WithdrawalHandler.ListWithdrawals)
	wallet.GET("/withdrawals/:tenantId/:tenantUserId", h.WithdrawalHandler.ListWithdrawals, mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"))
	wallet.POST("/withdrawals/request", h.WithdrawalHandler.RequestWithdrawal, mw.ValidateTenantUserBody(tenantUserRepo, "tenant_user_id"))
	wallet.POST("/withdrawals/:id/confirm", h.WithdrawalHandler.ConfirmWithdrawal, mw.RequireAdmin())
	wallet.POST("/withdrawals/:id/fail", h.WithdrawalHandler.FailWithdrawal, mw.RequireAdmin())

	if h.AutoWithdrawHandler != nil {
		wallet.GET("/auto-withdraw/:tenantId/:tenantUserId", h.AutoWithdrawHandler.GetConfig, mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"))
		wallet.PUT("/auto-withdraw", h.AutoWithdrawHandler.UpdateConfig, mw.ValidateTenantUserBody(tenantUserRepo, "tenant_user_id"))
	}

	if h.TradeQueryHandler != nil {
		wallet.GET("/trades", h.TradeQueryHandler.ListTradesDefault)
		wallet.GET("/trades/:ticket", h.TradeQueryHandler.GetTradeDetailByTicket)
		wallet.GET("/trades/:tenantId/:tenantUserId", h.TradeQueryHandler.ListTrades, mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"))
		wallet.GET("/trades/:tenantId/:tenantUserId/:ticket", h.TradeQueryHandler.GetTradeDetail, mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"))
		wallet.GET("/analytics/overview", h.TradeQueryHandler.GetOverviewAnalyticsDefault)
		wallet.GET("/analytics/overview/:tenantId/:tenantUserId", h.TradeQueryHandler.GetOverviewAnalytics, mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"))

		analytics := v1.Group("/analytics")
		analytics.Use(mw.AuthMiddleware(jwtManager))
		analytics.GET("/overview", h.TradeQueryHandler.GetOverviewAnalyticsDefault)
		analytics.GET("/overview/:tenantId/:tenantUserId", h.TradeQueryHandler.GetOverviewAnalytics, mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"))
		analytics.GET("/metrics", h.TradeQueryHandler.GetOverviewAnalyticsDefault)
	}
}

// healthCheck godoc
// @Summary Wallet Service Health
// @Description Health check and service readiness probe for the wallet service
// @Tags System
// @Produce json
// @Success 200 {object} response.ResponseModel{data=dto.WalletHealthResponse} "ok"
// @Router /health [get]
func healthCheck(c echo.Context) error {
	return response.Success(c, http.StatusOK, "ok", dto.WalletHealthResponse{
		Service: "wallet-svc",
		Status:  "ready",
	})
}
