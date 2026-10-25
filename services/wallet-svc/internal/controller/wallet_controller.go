package controller

import (
	"os"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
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

// GetBalance godoc
// @Summary Get User Wallet Balances
// @Description Retrieves Available, Pending, and Withdrawn balances.
// @Tags Wallet
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param tenantUserId path string true "Tenant User UUID"
// @Success 200 {object} response.ResponseModel "Wallet balance retrieved"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Router /balances/{tenantId}/{tenantUserId} [get]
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

// RegisterPayoutWallet godoc
// @Summary Register EVM Payout Wallet (BEP-20)
// @Description Registers a new EVM wallet address and sends 15-minute OTP.
// @Tags Wallet
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.RegisterPayoutWalletRequest true "Payout Wallet Payload"
// @Success 201 {object} response.ResponseModel "Wallet registered, OTP sent"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Router /payout-wallets [post]
func (c *WalletController) RegisterPayoutWallet(ctx *fiber.Ctx) error {
	var body dto.RegisterPayoutWalletRequest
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

// VerifyPayoutWalletOtp godoc
// @Summary Verify Payout Wallet OTP
// @Description Activates a registered payout wallet after OTP verification.
// @Tags Wallet
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.VerifyPayoutWalletOtpRequest true "OTP Verification Payload"
// @Success 200 {object} response.ResponseModel "Wallet verified and activated"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Router /payout-wallets/verify-otp [post]
func (c *WalletController) VerifyPayoutWalletOtp(ctx *fiber.Ctx) error {
	var body dto.VerifyPayoutWalletOtpRequest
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

// ListPayoutWallets godoc
// @Summary List User Payout Wallets
// @Tags Wallet
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param tenantUserId path string true "Tenant User UUID"
// @Success 200 {object} response.ResponseModel "Payout wallets retrieved"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Router /payout-wallets/{tenantId}/{tenantUserId} [get]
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
