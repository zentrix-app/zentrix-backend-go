package http

import (
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/swagger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	_ "github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/docs"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/config"
	mw "github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/middleware"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

type Handlers struct {
	TradeHandler      *TradeHandler
	TreeHandler       *TreeHandler
	AgreementHandler  *AgreementHandler
	WalletHandler     *WalletHandler
	WithdrawalHandler *WithdrawalHandler
}

func SetupRoutes(
	app *fiber.App,
	h Handlers,
	metrics *telemetry.Metrics,
	jwtManager *security.JWTManager,
	tenantUserRepo repository.TenantUserRepository,
	cfg *config.Config,
) {
	if cfg == nil || cfg.IsSwaggerEnabled() {
		swaggerPath := "/swagger"
		if cfg != nil && cfg.Server.SwaggerPath != "" {
			swaggerPath = cfg.Server.SwaggerPath
		}
		app.Get(strings.TrimRight(swaggerPath, "/")+"/*", swagger.HandlerDefault)
	}
	app.Get("/health", healthCheck)
	if metrics != nil {
		app.Get("/metrics", metrics.Handler)
	}

	api := app.Group("/api/v1/wallet")
	api.Get("/health", healthCheck)

	api.Use(mw.AuthMiddleware(jwtManager))

	// 1. Trade Ingestion & Clawback (Admin / Broker only)
	api.Post("/trades/ingest", mw.RequireAdmin(), h.TradeHandler.IngestTrade)
	api.Post("/trades/clawback", mw.RequireAdmin(), h.TradeHandler.IngestClawback)

	// 2. Tree & Referrals (Section 2)
	api.Post("/tree/f0", mw.RequireAdmin(), h.TreeHandler.CreateF0)
	api.Post("/tree/register-trader", mw.ValidateRegisterTrader(tenantUserRepo), h.TreeHandler.RegisterTrader)
	api.Post("/tree/link", mw.ValidateTenantUserBody(tenantUserRepo, "tenant_user_id"), h.TreeHandler.LinkReferral)
	api.Get("/tree/:tenantId/:tenantUserId", mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"), h.TreeHandler.GetDownline)

	// 3. Commission Agreements (Section 3)
	api.Post("/agreements/r1", mw.ValidateTenantUserBody(tenantUserRepo, "f0_tenant_user_id"), h.AgreementHandler.SetR1)
	api.Post("/agreements/r2", mw.ValidateTenantUserBody(tenantUserRepo, "f1_tenant_user_id"), h.AgreementHandler.SetR2)
	api.Get("/agreements/r1/:tenantId/:f0Id/:f1Id", mw.ValidateAgreementViewer(tenantUserRepo), h.AgreementHandler.GetCurrentR1)
	api.Get("/agreements/r2/:tenantId/:f1Id", mw.ValidateAgreementViewer(tenantUserRepo), h.AgreementHandler.GetCurrentR2)
	api.Get("/agreements/history/:tenantId/:parentTenantUserId", mw.ValidateTenantUserParam(tenantUserRepo, "parentTenantUserId"), h.AgreementHandler.ListHistory)

	// 4. Balances, Ledgers & Payout Wallets (Section 5)
	api.Get("/balances/:tenantId/:tenantUserId", mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"), h.WalletHandler.GetBalance)
	api.Get("/ledgers/:tenantId/:tenantUserId", mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"), h.WalletHandler.ListLedgers)
	api.Post("/payout-wallets", mw.ValidateTenantUserBody(tenantUserRepo, "tenant_user_id"), h.WalletHandler.RegisterPayoutWallet)
	api.Post("/payout-wallets/verify-otp", mw.ValidateTenantUserBody(tenantUserRepo, "tenant_user_id"), h.WalletHandler.VerifyPayoutWalletOtp)
	api.Get("/payout-wallets/:tenantId/:tenantUserId", mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"), h.WalletHandler.ListPayoutWallets)
	api.Put("/payout-wallets/:id/default", mw.ValidateTenantUserBody(tenantUserRepo, "tenant_user_id"), h.WalletHandler.SetDefaultPayoutWallet)
	api.Delete("/payout-wallets/:id", mw.ValidateTenantUserBody(tenantUserRepo, "tenant_user_id"), h.WalletHandler.DisablePayoutWallet)

	// 5. Withdrawals (Section 6)
	api.Post("/withdrawals/request", mw.ValidateTenantUserBody(tenantUserRepo, "tenant_user_id"), h.WithdrawalHandler.RequestWithdrawal)
	api.Get("/withdrawals/admin/needs-review", mw.RequireAdmin(), h.WithdrawalHandler.ListNeedsReview)
	api.Get("/withdrawals/:id", h.WithdrawalHandler.GetWithdrawal)
	api.Get("/withdrawals/:tenantId/:tenantUserId", mw.ValidateTenantUserParam(tenantUserRepo, "tenantUserId"), h.WithdrawalHandler.ListWithdrawals)
	api.Post("/withdrawals/:id/review", mw.RequireAdmin(), h.WithdrawalHandler.ReviewWithdrawal)
	api.Post("/withdrawals/:id/confirm", mw.RequireAdmin(), h.WithdrawalHandler.ConfirmWithdrawal)
	api.Post("/withdrawals/:id/fail", mw.RequireAdmin(), h.WithdrawalHandler.FailWithdrawal)
}

func healthCheck(c *fiber.Ctx) error {
	return response.Success(c, fiber.StatusOK, "ok", fiber.Map{
		"service": "wallet-svc",
		"status":  "ready",
	})
}
