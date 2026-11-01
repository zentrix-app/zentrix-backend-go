package http

import (
	"net/http"

	"github.com/labstack/echo/v4"
	echoSwagger "github.com/swaggo/echo-swagger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	_ "github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/docs"
	mw "github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/middleware"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
)

type Handlers struct {
	TradeHandler      *TradeHandler
	TreeHandler       *TreeHandler
	AgreementHandler  *AgreementHandler
	WalletHandler     *WalletHandler
	WithdrawalHandler *WithdrawalHandler
}

func SetupRoutes(
	e *echo.Echo,
	h Handlers,
	metrics *telemetry.Metrics,
	jwtManager *security.JWTManager,
	tenantUserRepo repository.TenantUserRepository,
) {
	e.GET("/swagger/*", echoSwagger.WrapHandler)
	e.GET("/health", healthCheck)
	if metrics != nil {
		e.GET("/metrics", metrics.Handler)
	}

	api := e.Group("/api/v1/wallet")
	api.GET("/health", healthCheck)

	api.Use(mw.AuthMiddleware(jwtManager))

	// 1. Trade Ingestion & Clawback (Admin / Broker only)
	api.POST("/trades/ingest", h.TradeHandler.IngestTrade, mw.RequireAdmin())
	api.POST("/trades/clawback", h.TradeHandler.IngestClawback, mw.RequireAdmin())

	// 2. Tree & Referrals (Section 2)
	api.POST("/tree/f0", h.TreeHandler.CreateF0, mw.RequireAdmin())
	api.POST("/tree/register-trader", h.TreeHandler.RegisterTrader, mw.ValidateRegisterTrader(tenantUserRepo))
	api.POST("/tree/link", h.TreeHandler.LinkReferral, mw.ValidateTenantUserBody(tenantUserRepo, "tenant_user_id"))
	api.GET("/tree/:tenantId/:tenantUserId", h.TreeHandler.GetDownline, mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"))

	// 3. Commission Agreements (Section 3)
	api.POST("/agreements/r1", h.AgreementHandler.SetR1, mw.ValidateTenantUserBody(tenantUserRepo, "f0_tenant_user_id"))
	api.POST("/agreements/r2", h.AgreementHandler.SetR2, mw.ValidateTenantUserBody(tenantUserRepo, "f1_tenant_user_id"))
	api.GET("/agreements/r1/:tenantId/:f0Id/:f1Id", h.AgreementHandler.GetCurrentR1, mw.ValidateAgreementViewer(tenantUserRepo))
	api.GET("/agreements/r2/:tenantId/:f1Id", h.AgreementHandler.GetCurrentR2, mw.ValidateAgreementViewer(tenantUserRepo))
	api.GET("/agreements/history/:tenantId/:parentTenantUserId", h.AgreementHandler.ListHistory, mw.ValidateTenantUserParam(tenantUserRepo, "parentTenantUserId"))

	// 4. Balances & Payout Wallets (Section 5)
	api.GET("/balances/:tenantId/:tenantUserId", h.WalletHandler.GetBalance, mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"))
	api.POST("/payout-wallets", h.WalletHandler.RegisterPayoutWallet, mw.ValidateTenantUserBody(tenantUserRepo, "tenant_user_id"))
	api.POST("/payout-wallets/verify-otp", h.WalletHandler.VerifyPayoutWalletOtp, mw.ValidateTenantUserBody(tenantUserRepo, "tenant_user_id"))
	api.GET("/payout-wallets/:tenantId/:tenantUserId", h.WalletHandler.ListPayoutWallets, mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"))

	// 5. Withdrawals (Section 6)
	api.POST("/withdrawals/request", h.WithdrawalHandler.RequestWithdrawal, mw.ValidateTenantUserBody(tenantUserRepo, "tenant_user_id"))
	api.POST("/withdrawals/:id/confirm", h.WithdrawalHandler.ConfirmWithdrawal, mw.RequireAdmin())
	api.POST("/withdrawals/:id/fail", h.WithdrawalHandler.FailWithdrawal, mw.RequireAdmin())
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
