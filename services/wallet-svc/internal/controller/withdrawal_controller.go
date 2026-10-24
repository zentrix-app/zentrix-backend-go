package controller

import (
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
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

// RequestWithdrawal handles POST /api/v1/wallet/withdrawals/request.
func (c *WithdrawalController) RequestWithdrawal(ctx *fiber.Ctx) error {
	var body struct {
		TenantID       string `json:"tenant_id"`
		TenantUserID   string `json:"tenant_user_id"`
		UserWalletID   string `json:"user_wallet_id"`
		Amount         string `json:"amount"` // min 10
		IdempotencyKey string `json:"idempotency_key"`
		WalletAddress  string `json:"wallet_address"`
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

// ConfirmWithdrawal handles POST /api/v1/wallet/withdrawals/:id/confirm.
func (c *WithdrawalController) ConfirmWithdrawal(ctx *fiber.Ctx) error {
	wID, err := uuid.Parse(ctx.Params("id"))
	if err != nil {
		return response.BadRequest(ctx, "invalid withdrawal id")
	}

	var body struct {
		BlockNumber int64  `json:"block_number"`
		TxHash      string `json:"tx_hash"`
	}
	if err := ctx.BodyParser(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	w, err := c.walletSvc.ConfirmWithdrawal(ctx.UserContext(), wID, body.BlockNumber, body.TxHash)
	if err != nil {
		return response.Error(ctx, fiber.StatusBadRequest, err.Error(), err)
	}

	return response.Success(ctx, fiber.StatusOK, "withdrawal confirmed", w)
}

// FailWithdrawal handles POST /api/v1/wallet/withdrawals/:id/fail.
func (c *WithdrawalController) FailWithdrawal(ctx *fiber.Ctx) error {
	wID, err := uuid.Parse(ctx.Params("id"))
	if err != nil {
		return response.BadRequest(ctx, "invalid withdrawal id")
	}

	var body struct {
		Reason string `json:"reason"`
	}
	if err := ctx.BodyParser(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	w, err := c.walletSvc.FailWithdrawal(ctx.UserContext(), wID, body.Reason)
	if err != nil {
		return response.Error(ctx, fiber.StatusBadRequest, err.Error(), err)
	}

	return response.Success(ctx, fiber.StatusOK, "withdrawal failed and refunded", w)
}
