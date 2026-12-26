package http

import (
	"errors"
	"net/http"
	"os"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	coremw "github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

type WalletHandler struct {
	logger          logger.Logger
	walletSvc       service.WalletService
	payoutWalletSvc service.PayoutWalletService
}

func NewWalletHandler(
	log logger.Logger,
	walletSvc service.WalletService,
	payoutWalletSvc service.PayoutWalletService,
) *WalletHandler {
	return &WalletHandler{
		logger:          log,
		walletSvc:       walletSvc,
		payoutWalletSvc: payoutWalletSvc,
	}
}

// GetBalance godoc
// @Summary Get User Wallet Balances
// @Description Retrieves Available, Pending, Held (commission waiting for the broker's payment) and Withdrawn balances. frozen_reason is returned to admins only.
// @Tags Wallet
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param tenantUserId path string true "Tenant User UUID"
// @Success 200 {object} response.ResponseModel{data=entity.WalletAccount} "Wallet balance retrieved"
// @Failure 400 {object} response.ResponseModel "Invalid UUID"
// @Failure 403 {object} response.ResponseModel "Another member's account, or a tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "Tenant user not found"
// @Router /balances/{tenantId}/{tenantUserId} [get]
func (h *WalletHandler) GetBalance(ctx echo.Context) error {
	tID, err := uuid.Parse(ctx.Param("tenantId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenantId")
	}
	tuID, err := uuid.Parse(ctx.Param("tenantUserId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenantUserId")
	}

	wallet, err := h.walletSvc.GetWallet(ctx.Request().Context(), tID, tuID)
	if err != nil {
		return response.InternalError(ctx, "get wallet balance failed", err)
	}

	if _, isAdmin := reviewerID(ctx); !isAdmin {
		wallet.FrozenReason = nil
	}

	return response.Success(ctx, http.StatusOK, "wallet balance retrieved", wallet)
}

// RegisterPayoutWallet godoc
// @Summary Register EVM Payout Wallet (BEP-20) (member only)
// @Description Registers a new EVM wallet address and sends 15-minute OTP. Registering the same address again sends a new code. otp_code is returned only when APP_ENV is local or development.
// @Tags Wallet
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.RegisterPayoutWalletRequest true "Payout Wallet Payload"
// @Success 201 {object} response.ResponseModel{data=object{wallet=entity.UserWallet,otp_code=string}} "Wallet registered, OTP sent"
// @Failure 400 {object} response.ResponseModel "Bad request, invalid address, or the email is not verified"
// @Failure 403 {object} response.ResponseModel "Not the member"
// @Failure 404 {object} response.ResponseModel "Tenant user not found"
// @Failure 422 {object} response.ResponseModel "address_sanctioned: the address is on a sanctions list"
// @Failure 429 {object} response.ResponseModel "A code was just sent, or the 24-hour limit is reached"
// @Failure 503 {object} response.ResponseModel "address_screen_unavailable: the sanctions list cannot be read right now"
// @Router /payout-wallets [post]
func (h *WalletHandler) RegisterPayoutWallet(ctx echo.Context) error {
	var body dto.RegisterPayoutWalletRequest
	if err := ctx.Bind(&body); err != nil {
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
	if denied, err := denyForeignBody(ctx, tID, tuID); denied {
		return err
	}

	wallet, otpCode, err := h.payoutWalletSvc.RegisterWallet(ctx.Request().Context(), tID, tuID, body.WalletAddress)
	if err != nil {
		return otpError(ctx, err)
	}

	respData := echo.Map{
		"wallet": wallet,
	}
	if env := os.Getenv("APP_ENV"); env == "local" || env == "development" {
		respData["otp_code"] = otpCode
	}

	return response.Success(ctx, http.StatusCreated, "payout wallet registered, OTP sent to email", respData)
}

// VerifyPayoutWalletOtp godoc
// @Summary Verify Payout Wallet OTP (member only)
// @Description Activates a registered payout wallet after OTP verification and makes it the default. usable_at is when withdrawals to an address added after the first one open. A code is void after 5 wrong tries.
// @Tags Wallet
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.VerifyPayoutWalletOtpRequest true "OTP Verification Payload"
// @Success 200 {object} response.ResponseModel{data=entity.UserWallet} "Wallet verified and activated"
// @Failure 400 {object} response.ResponseModel "Bad request, wrong or expired code, or not the member's wallet"
// @Failure 403 {object} response.ResponseModel "Not the member"
// @Failure 404 {object} response.ResponseModel "Tenant user not found"
// @Failure 429 {object} response.ResponseModel "Too many wrong codes in 24 hours"
// @Router /payout-wallets/verify-otp [post]
func (h *WalletHandler) VerifyPayoutWalletOtp(ctx echo.Context) error {
	var body dto.VerifyPayoutWalletOtpRequest
	if err := ctx.Bind(&body); err != nil {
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
	if denied, err := denyForeignBody(ctx, tID, tuID); denied {
		return err
	}
	uwID, err := uuid.Parse(body.UserWalletID)
	if err != nil {
		return response.BadRequest(ctx, "invalid user_wallet_id")
	}

	wallet, err := h.payoutWalletSvc.VerifyWalletOtp(ctx.Request().Context(), tID, tuID, uwID, body.OtpCode)
	if err != nil {
		return otpError(ctx, err)
	}

	return response.Success(ctx, http.StatusOK, "payout wallet verified and activated", wallet)
}

// RemovePayoutWallet godoc
// @Summary Remove a Payout Wallet (member only)
// @Description Disables the caller's own address and any auto-withdraw that pays to it; the newest other verified address becomes the default.
// @Tags Wallet
// @Produce json
// @Security BearerAuth
// @Param id path string true "Payout Wallet UUID"
// @Success 200 {object} response.ResponseModel{data=entity.UserWallet} "Payout wallet removed"
// @Failure 400 {object} response.ResponseModel "Invalid id"
// @Failure 403 {object} response.ResponseModel "Not a member"
// @Failure 404 {object} response.ResponseModel "wallet_not_found: not one of the caller's wallets"
// @Failure 409 {object} response.ResponseModel "wallet_in_use: a withdrawal to it is still running"
// @Router /payout-wallets/{id} [delete]
func (h *WalletHandler) RemovePayoutWallet(ctx echo.Context) error {
	id, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		return response.BadRequest(ctx, "invalid id")
	}
	caller, _ := ctx.Get(coremw.LocalsCaller).(*security.CallerClaims)
	if caller == nil {
		return response.Unauthorized(ctx, "Authentication required")
	}
	wallet, err := h.payoutWalletSvc.RemoveWallet(ctx.Request().Context(), caller.TenantID, caller.TenantUserID, id)
	if err != nil {
		return memberActionError(ctx, http.StatusBadRequest, err)
	}
	return response.Success(ctx, http.StatusOK, "payout wallet removed", wallet)
}

// ListPayoutWallets godoc
// @Summary List User Payout Wallets
// @Description Every address in any status, newest first.
// @Tags Wallet
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param tenantUserId path string true "Tenant User UUID"
// @Success 200 {object} response.ResponseModel{data=[]entity.UserWallet} "Payout wallets retrieved"
// @Failure 400 {object} response.ResponseModel "Invalid UUID"
// @Failure 403 {object} response.ResponseModel "Another member's account, or a tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "Tenant user not found"
// @Router /payout-wallets/{tenantId}/{tenantUserId} [get]
func (h *WalletHandler) ListPayoutWallets(ctx echo.Context) error {
	tID, err := uuid.Parse(ctx.Param("tenantId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenantId")
	}
	tuID, err := uuid.Parse(ctx.Param("tenantUserId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenantUserId")
	}

	wallets, err := h.payoutWalletSvc.ListWallets(ctx.Request().Context(), tID, tuID)
	if err != nil {
		return response.InternalError(ctx, "list payout wallets failed", err)
	}

	return response.Success(ctx, http.StatusOK, "payout wallets retrieved", wallets)
}

func otpError(ctx echo.Context, err error) error {
	status := http.StatusBadRequest
	if errors.Is(err, service.ErrOtpCooldown) || errors.Is(err, service.ErrOtpDailyLimit) {
		status = http.StatusTooManyRequests
	}
	if errors.Is(err, service.ErrAddressSanctioned) || errors.Is(err, service.ErrAddressScreenUnavailable) {
		return memberActionError(ctx, status, err)
	}
	return requestError(ctx, status, err)
}
