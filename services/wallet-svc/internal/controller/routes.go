package controller

import (
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/swagger"
	_ "github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/docs"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	mw "github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/middleware"
)

type Controllers struct {
	TradeController      *TradeController
	TreeController       *TreeController
	AgreementController  *AgreementController
	WalletController     *WalletController
	WithdrawalController *WithdrawalController
}

func SetupRoutes(
	app *fiber.App,
	c Controllers,
	metrics *telemetry.Metrics,
	jwtManager *security.JWTManager,
	tenantUserRepo repository.TenantUserRepository,
) {
	app.Get("/swagger/*", swagger.HandlerDefault)
	app.Get("/health", healthCheck)
	if metrics != nil {
		app.Get("/metrics", metrics.Handler)
	}

	api := app.Group("/api/v1/wallet")
	api.Get("/health", healthCheck)

	if jwtManager != nil {
		api.Use(mw.AuthMiddleware(jwtManager))
	}

	// 1. Trade Ingestion & Clawback (Admin / Broker only)
	api.Post("/trades/ingest", mw.RequireAdmin(), c.TradeController.IngestTrade)
	api.Post("/trades/clawback", mw.RequireAdmin(), c.TradeController.IngestClawback)

	// 2. Tree & Referrals (Section 2)
	api.Post("/tree/f0", mw.RequireAdmin(), c.TreeController.CreateF0)
	api.Post("/tree/register-trader", mw.ValidateRegisterTrader(), c.TreeController.RegisterTrader)
	api.Post("/tree/link", mw.ValidateTenantUserBody(tenantUserRepo, "tenant_user_id"), c.TreeController.LinkReferral)
	api.Get("/tree/:tenantId/:tenantUserId", mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"), c.TreeController.GetDownline)

	// 3. Commission Agreements (Section 3)
	api.Post("/agreements/r1", mw.ValidateTenantUserBody(tenantUserRepo, "f0_tenant_user_id"), c.AgreementController.SetR1)
	api.Post("/agreements/r2", mw.ValidateTenantUserBody(tenantUserRepo, "f1_tenant_user_id"), c.AgreementController.SetR2)
	api.Get("/agreements/r1/:tenantId/:f0Id/:f1Id", c.AgreementController.GetCurrentR1)
	api.Get("/agreements/r2/:tenantId/:f1Id", c.AgreementController.GetCurrentR2)
	api.Get("/agreements/history/:tenantId/:parentTenantUserId", mw.ValidateTenantUserParam(tenantUserRepo, "parentTenantUserId"), c.AgreementController.ListHistory)

	// 4. Balances & Payout Wallets (Section 5)
	api.Get("/balances/:tenantId/:tenantUserId", mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"), c.WalletController.GetBalance)
	api.Post("/payout-wallets", mw.ValidateTenantUserBody(tenantUserRepo, "tenant_user_id"), c.WalletController.RegisterPayoutWallet)
	api.Post("/payout-wallets/verify-otp", c.WalletController.VerifyPayoutWalletOtp)
	api.Get("/payout-wallets/:tenantId/:tenantUserId", mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"), c.WalletController.ListPayoutWallets)

	// 5. Withdrawals (Section 6)
	api.Post("/withdrawals/request", mw.ValidateTenantUserBody(tenantUserRepo, "tenant_user_id"), c.WithdrawalController.RequestWithdrawal)
	api.Post("/withdrawals/:id/confirm", mw.RequireAdmin(), c.WithdrawalController.ConfirmWithdrawal)
	api.Post("/withdrawals/:id/fail", mw.RequireAdmin(), c.WithdrawalController.FailWithdrawal)
}

func healthCheck(c *fiber.Ctx) error {
	return response.Success(c, fiber.StatusOK, "ok", fiber.Map{
		"service": "wallet-svc",
		"status":  "ready",
	})
}
