package http

import (
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/swaggerdocs"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/docs"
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

	SettlementHandler    *SettlementHandler
	PlatformHandler      *PlatformHandler
	IngestFailureHandler *IngestFailureHandler
}

func SetupRoutes(
	e *echo.Echo,
	h Handlers,
	metrics *telemetry.Metrics,
	jwtManager *security.JWTManager,
	tenantUserRepo repository.TenantUserRepository,
	admin AdminGuard,
) {
	swaggerdocs.Mount(e, "wallet", docs.Flows)
	e.GET("/health", healthCheck)
	if metrics != nil {
		e.GET("/metrics", metrics.Handler)
	}

	v1 := e.Group("/api/v1")
	wallet := v1.Group("/wallet")
	wallet.Use(mw.AuthMiddleware(jwtManager), admin.Access, admin.attach)

	wallet.POST("/trades/ingest", h.TradeHandler.IngestTrade, mw.RequireAdmin(), requireJSON, adminaccess.RequireSuperAdmin())
	wallet.POST("/trades/clawback", h.TradeHandler.IngestClawback, mw.RequireAdmin(), requireJSON, adminaccess.RequireSuperAdmin())

	wallet.POST("/tree/register-trader", h.TreeHandler.RegisterTrader, mw.MemberOrSuperAdmin(), mw.ValidateRegisterTrader(tenantUserRepo))
	wallet.GET("/tree/me", h.TreeHandler.GetMyNode)
	wallet.GET("/tree/:tenantId/:tenantUserId", h.TreeHandler.GetDownline, mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"))

	member := mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId")
	wallet.POST("/members/:tenantId/:tenantUserId/suspend", h.TreeHandler.SuspendMember, mw.RequireAdmin(), requireJSON, member)
	wallet.POST("/members/:tenantId/:tenantUserId/activate", h.TreeHandler.ActivateMember, mw.RequireAdmin(), requireJSON, member)

	wallet.POST("/agreements/r1", h.AgreementHandler.SetR1, mw.MemberOrSuperAdmin(), mw.ValidateTenantUserBody(tenantUserRepo, "f0_tenant_user_id"))
	wallet.POST("/agreements/r2", h.AgreementHandler.SetR2, mw.MemberOrSuperAdmin(), mw.ValidateTenantUserBody(tenantUserRepo, "f1_tenant_user_id"))
	wallet.GET("/agreements/mine", h.AgreementHandler.MyRates, mw.RequireMember())
	wallet.GET("/agreements/r1/:tenantId/:f0Id/:f1Id", h.AgreementHandler.GetCurrentR1, mw.ValidateAgreementViewer(tenantUserRepo))
	wallet.GET("/agreements/r2/:tenantId/:f1Id", h.AgreementHandler.GetCurrentR2, mw.ValidateAgreementViewer(tenantUserRepo))
	wallet.GET("/agreements/history/:tenantId/:parentTenantUserId", h.AgreementHandler.ListHistory, mw.ValidateTenantUserParam(tenantUserRepo, "parentTenantUserId"))

	wallet.GET("/balances/:tenantId/:tenantUserId", h.WalletHandler.GetBalance, mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"))
	wallet.POST("/accounts/:tenantId/:tenantUserId/freeze", h.WalletHandler.FreezeWallet, mw.RequireAdmin(), requireJSON, member)
	wallet.POST("/accounts/:tenantId/:tenantUserId/unfreeze", h.WalletHandler.UnfreezeWallet, mw.RequireAdmin(), requireJSON, member)
	wallet.POST("/accounts/:tenantId/:tenantUserId/adjust", h.WalletHandler.AdjustWallet, mw.RequireAdmin(), requireJSON, adminaccess.RequireSuperAdmin(), member)
	wallet.GET("/accounts/:tenantId/:tenantUserId/ledger", h.WalletHandler.ListLedger, mw.RequireAdmin(), member)
	wallet.GET("/ledger", h.WalletHandler.ListMyLedger, mw.RequireMember())

	if h.SettlementHandler != nil {
		wallet.POST("/settlements", h.SettlementHandler.CreateSettlement, mw.RequireAdmin(), requireJSON, adminaccess.RequireSuperAdmin())
		wallet.POST("/settlements/:id/payments", h.SettlementHandler.AddPayment, mw.RequireAdmin(), requireJSON, adminaccess.RequireSuperAdmin())
		wallet.DELETE("/settlements/:id/payments/:paymentId", h.SettlementHandler.VoidPayment, mw.RequireAdmin(), adminaccess.RequireSuperAdmin())
		wallet.POST("/settlements/:id/release", h.SettlementHandler.ReleaseSettlement, mw.RequireAdmin(), requireJSON, adminaccess.RequireSuperAdmin())
		wallet.DELETE("/settlements/:id", h.SettlementHandler.DeleteSettlement, mw.RequireAdmin(), adminaccess.RequireSuperAdmin())
		wallet.PUT("/settlement-rules/:tenantId", h.SettlementHandler.SetSettlementRule, mw.RequireAdmin(), requireJSON, adminaccess.RequireSuperAdmin())
		wallet.POST("/broker-wallets", h.SettlementHandler.AddBrokerWallet, mw.RequireAdmin(), requireJSON, adminaccess.RequireSuperAdmin())
		wallet.DELETE("/broker-wallets/:id", h.SettlementHandler.RemoveBrokerWallet, mw.RequireAdmin(), adminaccess.RequireSuperAdmin())
		wallet.POST("/deposits/:id/ignore", h.SettlementHandler.IgnoreDeposit, mw.RequireAdmin(), requireJSON, adminaccess.RequireSuperAdmin())
		wallet.POST("/deposits/:id/restore", h.SettlementHandler.RestoreDeposit, mw.RequireAdmin(), requireJSON, adminaccess.RequireSuperAdmin())
	}
	if h.PlatformHandler != nil {
		wallet.PUT("/platform-fees/:tenantId", h.PlatformHandler.SetPlatformFee, mw.RequireAdmin(), requireJSON, adminaccess.RequireSuperAdmin())
		wallet.DELETE("/platform-fees/:tenantId", h.PlatformHandler.EndPlatformFee, mw.RequireAdmin(), adminaccess.RequireSuperAdmin())
		wallet.POST("/platform-transfers", h.PlatformHandler.RecordPlatformTransfer, mw.RequireAdmin(), requireJSON, adminaccess.RequireSuperAdmin())
		wallet.POST("/platform-transfers/:id/void", h.PlatformHandler.VoidPlatformTransfer, mw.RequireAdmin(), requireJSON, adminaccess.RequireSuperAdmin())
	}
	if h.IngestFailureHandler != nil {
		wallet.POST("/ingest-failures/:id/retry", h.IngestFailureHandler.RetryIngestFailure, mw.RequireAdmin(), requireJSON)
		wallet.POST("/ingest-failures/:id/ignore", h.IngestFailureHandler.IgnoreIngestFailure, mw.RequireAdmin(), requireJSON)
	}

	wallet.POST("/payout-wallets", h.WalletHandler.RegisterPayoutWallet, mw.RequireMember(), mw.ValidateTenantUserBody(tenantUserRepo, "tenant_user_id"))
	wallet.POST("/payout-wallets/verify-otp", h.WalletHandler.VerifyPayoutWalletOtp, mw.RequireMember(), mw.ValidateTenantUserBody(tenantUserRepo, "tenant_user_id"))
	wallet.DELETE("/payout-wallets/:id", h.WalletHandler.RemovePayoutWallet, mw.RequireMember())
	wallet.GET("/payout-wallets/:tenantId/:tenantUserId", h.WalletHandler.ListPayoutWallets, mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"))

	wallet.GET("/withdrawals", h.WithdrawalHandler.ListWithdrawals)
	wallet.GET("/withdrawals/limits", h.WithdrawalHandler.GetLimits)
	wallet.GET("/withdrawals/:tenantId/:tenantUserId", h.WithdrawalHandler.ListWithdrawals, mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"))
	wallet.POST("/withdrawals/request", h.WithdrawalHandler.RequestWithdrawal, mw.MemberOrSuperAdmin(), mw.ValidateTenantUserBody(tenantUserRepo, "tenant_user_id"))
	wallet.POST("/withdrawals/:id/cancel", h.WithdrawalHandler.CancelWithdrawal, mw.RequireMember())
	wallet.POST("/withdrawals/:id/approve", h.WithdrawalHandler.ApproveWithdrawal, mw.RequireAdmin(), requireJSON)
	wallet.POST("/withdrawals/:id/reject", h.WithdrawalHandler.RejectWithdrawal, mw.RequireAdmin(), requireJSON)
	wallet.POST("/withdrawals/:id/confirm", h.WithdrawalHandler.ConfirmWithdrawal, mw.RequireAdmin(), requireJSON)
	wallet.POST("/withdrawals/:id/fail", h.WithdrawalHandler.FailWithdrawal, mw.RequireAdmin(), requireJSON)

	if h.AutoWithdrawHandler != nil {
		wallet.GET("/auto-withdraw/:tenantId/:tenantUserId", h.AutoWithdrawHandler.GetConfig, mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"))
		wallet.PUT("/auto-withdraw", h.AutoWithdrawHandler.UpdateConfig, mw.MemberOrSuperAdmin(), mw.ValidateTenantUserBody(tenantUserRepo, "tenant_user_id"))
	}

	if h.TradeQueryHandler != nil {
		wallet.GET("/trades", h.TradeQueryHandler.ListTradesDefault)
		wallet.GET("/trades/:ticket", h.TradeQueryHandler.GetTradeDetailByTicket)
		wallet.GET("/trades/:tenantId/:tenantUserId", h.TradeQueryHandler.ListTrades, mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"))
		wallet.GET("/trades/:tenantId/:tenantUserId/:ticket", h.TradeQueryHandler.GetTradeDetail, mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"))
		wallet.GET("/earnings/summary", h.TradeQueryHandler.GetEarningsSummary)
		wallet.GET("/analytics/overview", h.TradeQueryHandler.GetOverviewAnalyticsDefault)
		wallet.GET("/analytics/overview/:tenantId/:tenantUserId", h.TradeQueryHandler.GetOverviewAnalytics, mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"))

		analytics := v1.Group("/analytics")
		analytics.Use(mw.AuthMiddleware(jwtManager), admin.Access, admin.attach)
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
