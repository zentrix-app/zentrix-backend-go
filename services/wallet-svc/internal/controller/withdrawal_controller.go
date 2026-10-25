package controller

import (
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

type WithdrawalController struct {
	logger    logger.Logger
	walletSvc service.WalletService
}

func NewWithdrawalController(log logger.Logger, walletSvc service.WalletService) *WithdrawalController {
	return &WithdrawalController{
		logger:    log,
		walletSvc: walletSvc,
	}
}

// RequestWithdrawal godoc
// @Summary Request USDT Withdrawal (BEP-20)
// @Description Submits a withdrawal request (1 USD = 1 USDT, min 10 USDT, fee 0.2 USDT).
// @Tags Withdrawals
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.RequestWithdrawalRequest true "Withdrawal Request Payload"
// @Success 201 {object} response.ResponseModel "Withdrawal requested"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Router /withdrawals/request [post]
func (c *WithdrawalController) RequestWithdrawal(ctx *fiber.Ctx) error {
	var body dto.RequestWithdrawalRequest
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
	amount, err := decimal.NewFromString(body.Amount)
	if err != nil {
		return response.BadRequest(ctx, "invalid amount")
	}

	w, err := c.walletSvc.RequestWithdrawal(ctx.UserContext(), service.RequestWithdrawalCommand{
		TenantID:       tID,
		TenantUserID:   tuID,
		UserWalletID:   uwID,
		Amount:         amount,
		IdempotencyKey: body.IdempotencyKey,
		WalletAddress:  body.WalletAddress,
	})
	if err != nil {
		return response.Error(ctx, fiber.StatusBadRequest, err.Error(), err)
	}

	return response.Success(ctx, fiber.StatusCreated, "withdrawal requested", w)
}

// ConfirmWithdrawal godoc
// @Summary Confirm On-Chain Withdrawal (Admin)
// @Tags Withdrawals
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Withdrawal UUID"
// @Param request body dto.ConfirmWithdrawalRequest true "On-chain Confirmation Details"
// @Success 200 {object} response.ResponseModel "Withdrawal confirmed"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Router /withdrawals/{id}/confirm [post]
func (c *WithdrawalController) ConfirmWithdrawal(ctx *fiber.Ctx) error {
	wID, err := uuid.Parse(ctx.Params("id"))
	if err != nil {
		return response.BadRequest(ctx, "invalid withdrawal id")
	}

	var body dto.ConfirmWithdrawalRequest
	if err := ctx.BodyParser(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	w, err := c.walletSvc.ConfirmWithdrawal(ctx.UserContext(), wID, body.BlockNumber, body.TxHash)
	if err != nil {
		return response.Error(ctx, fiber.StatusBadRequest, err.Error(), err)
	}

	return response.Success(ctx, fiber.StatusOK, "withdrawal confirmed", w)
}

// FailWithdrawal godoc
// @Summary Fail and Refund Withdrawal (Admin)
// @Tags Withdrawals
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Withdrawal UUID"
// @Param request body dto.FailWithdrawalRequest true "Failure Reason"
// @Success 200 {object} response.ResponseModel "Withdrawal failed and refunded"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Router /withdrawals/{id}/fail [post]
func (c *WithdrawalController) FailWithdrawal(ctx *fiber.Ctx) error {
	wID, err := uuid.Parse(ctx.Params("id"))
	if err != nil {
		return response.BadRequest(ctx, "invalid withdrawal id")
	}

	var body dto.FailWithdrawalRequest
	if err := ctx.BodyParser(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	w, err := c.walletSvc.FailWithdrawal(ctx.UserContext(), wID, body.Reason)
	if err != nil {
		return response.Error(ctx, fiber.StatusBadRequest, err.Error(), err)
	}

	return response.Success(ctx, fiber.StatusOK, "withdrawal failed and refunded", w)
}
