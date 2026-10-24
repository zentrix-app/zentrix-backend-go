package controller

import (
	"os"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

type WalletController struct {
	logger          logger.Logger
	walletSvc       service.WalletService
	payoutWalletSvc service.PayoutWalletService
}

func NewWalletController(
	log logger.Logger,
	walletSvc service.WalletService,
	payoutWalletSvc service.PayoutWalletService,
) *WalletController {
	return &WalletController{
		logger:          log,
		walletSvc:       walletSvc,
		payoutWalletSvc: payoutWalletSvc,
	}
}

// GetBalance handles GET /api/v1/wallet/balances/:tenantId/:tenantUserId.
func (c *WalletController) GetBalance(ctx *fiber.Ctx) error {
	tID, err := uuid.Parse(ctx.Params("tenantId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenantId")
	}
	tuID, err := uuid.Parse(ctx.Params("tenantUserId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenantUserId")
	}

	wallet, err := c.walletSvc.GetWallet(ctx.UserContext(), tID, tuID)
	if err != nil {
		return response.InternalError(ctx, "get wallet balance failed", err)
	}

	return response.Success(ctx, fiber.StatusOK, "wallet balance retrieved", wallet)
}

// RegisterPayoutWallet handles POST /api/v1/wallet/payout-wallets.
func (c *WalletController) RegisterPayoutWallet(ctx *fiber.Ctx) error {
	var body struct {
		TenantID      string `json:"tenant_id"`
		TenantUserID  string `json:"tenant_user_id"`
		WalletAddress string `json:"wallet_address"`
	}
	if err := ctx.BodyParser(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	tID, err := uuid.Parse(body.TenantID)
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_id")
	}
	tuID, err := uuid.Parse(body.TenantUserID)
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_user_id")
	}

	wallet, otpCode, err := c.payoutWalletSvc.RegisterWallet(ctx.UserContext(), tID, tuID, body.WalletAddress)
	if err != nil {
		return response.Error(ctx, fiber.StatusBadRequest, err.Error(), err)
	}

	respData := fiber.Map{
		"wallet": wallet,
	}
	if env := os.Getenv("APP_ENV"); env == "local" || env == "development" {
		respData["otp_code"] = otpCode
	}

	return response.Success(ctx, fiber.StatusCreated, "payout wallet registered, OTP sent to email", respData)
}

// VerifyPayoutWalletOtp handles POST /api/v1/wallet/payout-wallets/verify-otp.
func (c *WalletController) VerifyPayoutWalletOtp(ctx *fiber.Ctx) error {
	var body struct {
		TenantID     string `json:"tenant_id"`
		TenantUserID string `json:"tenant_user_id"`
		UserWalletID string `json:"user_wallet_id"`
		OtpCode      string `json:"otp_code"`
	}
	if err := ctx.BodyParser(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	tID, err := uuid.Parse(body.TenantID)
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_id")
	}
	tuID, err := uuid.Parse(body.TenantUserID)
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_user_id")
	}
	uwID, err := uuid.Parse(body.UserWalletID)
	if err != nil {
		return response.BadRequest(ctx, "invalid user_wallet_id")
	}

	wallet, err := c.payoutWalletSvc.VerifyWalletOtp(ctx.UserContext(), tID, tuID, uwID, body.OtpCode)
	if err != nil {
		return response.Error(ctx, fiber.StatusBadRequest, err.Error(), err)
	}

	return response.Success(ctx, fiber.StatusOK, "payout wallet verified and activated", wallet)
}

// ListPayoutWallets handles GET /api/v1/wallet/payout-wallets/:tenantId/:tenantUserId.
func (c *WalletController) ListPayoutWallets(ctx *fiber.Ctx) error {
	tID, err := uuid.Parse(ctx.Params("tenantId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenantId")
	}
	tuID, err := uuid.Parse(ctx.Params("tenantUserId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenantUserId")
	}

	wallets, err := c.payoutWalletSvc.ListWallets(ctx.UserContext(), tID, tuID)
	if err != nil {
		return response.InternalError(ctx, "list payout wallets failed", err)
	}

	return response.Success(ctx, fiber.StatusOK, "payout wallets retrieved", wallets)
}
