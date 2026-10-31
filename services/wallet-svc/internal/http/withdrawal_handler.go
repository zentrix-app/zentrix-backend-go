package http

import (
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

type WithdrawalHandler struct {
	logger    logger.Logger
	walletSvc service.WalletService
}

func NewWithdrawalHandler(log logger.Logger, walletSvc service.WalletService) *WithdrawalHandler {
	return &WithdrawalHandler{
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
func (h *WithdrawalHandler) RequestWithdrawal(ctx *fiber.Ctx) error {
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

	w, err := h.walletSvc.RequestWithdrawal(ctx.UserContext(), service.RequestWithdrawalCommand{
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
func (h *WithdrawalHandler) ConfirmWithdrawal(ctx *fiber.Ctx) error {
	wID, err := uuid.Parse(ctx.Params("id"))
	if err != nil {
		return response.BadRequest(ctx, "invalid withdrawal id")
	}

	var body dto.ConfirmWithdrawalRequest
	if err := ctx.BodyParser(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	w, err := h.walletSvc.ConfirmWithdrawal(ctx.UserContext(), wID, body.BlockNumber, body.TxHash)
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
func (h *WithdrawalHandler) FailWithdrawal(ctx *fiber.Ctx) error {
	wID, err := uuid.Parse(ctx.Params("id"))
	if err != nil {
		return response.BadRequest(ctx, "invalid withdrawal id")
	}

	var body dto.FailWithdrawalRequest
	if err := ctx.BodyParser(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	w, err := h.walletSvc.FailWithdrawal(ctx.UserContext(), wID, body.Reason)
	if err != nil {
		return response.Error(ctx, fiber.StatusBadRequest, err.Error(), err)
	}

	return response.Success(ctx, fiber.StatusOK, "withdrawal failed and refunded", w)
}

// GetWithdrawal godoc
// @Summary Get Withdrawal Details
// @Tags Withdrawals
// @Produce json
// @Security BearerAuth
// @Param id path string true "Withdrawal UUID"
// @Success 200 {object} response.ResponseModel "Withdrawal retrieved"
// @Failure 404 {object} response.ResponseModel "Not found"
// @Router /withdrawals/{id} [get]
func (h *WithdrawalHandler) GetWithdrawal(ctx *fiber.Ctx) error {
	wID, err := uuid.Parse(ctx.Params("id"))
	if err != nil {
		return response.BadRequest(ctx, "invalid withdrawal id")
	}

	w, err := h.walletSvc.GetWithdrawal(ctx.UserContext(), wID)
	if err != nil {
		return response.NotFound(ctx, "withdrawal not found")
	}

	return response.Success(ctx, fiber.StatusOK, "withdrawal retrieved", w)
}

// ListWithdrawals godoc
// @Summary List User Withdrawals
// @Tags Withdrawals
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param tenantUserId path string true "Tenant User UUID"
// @Param status query string false "Filter by status (PENDING, BROADCAST, CONFIRMED, FAILED, NEEDS_REVIEW)"
// @Param limit query int false "Pagination limit"
// @Param offset query int false "Pagination offset"
// @Success 200 {object} response.ResponseModel "Withdrawals retrieved"
// @Router /withdrawals/{tenantId}/{tenantUserId} [get]
func (h *WithdrawalHandler) ListWithdrawals(ctx *fiber.Ctx) error {
	tID, err := uuid.Parse(ctx.Params("tenantId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_id")
	}
	tuID, err := uuid.Parse(ctx.Params("tenantUserId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_user_id")
	}

	status := ctx.Query("status")
	limit := ctx.QueryInt("limit", 20)
	offset := ctx.QueryInt("offset", 0)

	items, total, err := h.walletSvc.ListWithdrawals(ctx.UserContext(), tID, tuID, status, limit, offset)
	if err != nil {
		return response.InternalError(ctx, "failed to list withdrawals", err)
	}

	return response.Success(ctx, fiber.StatusOK, "withdrawals retrieved", dto.WithdrawalListResponse{
		Total: total,
 		Items: items,
 	})
 }

// ListNeedsReview godoc
// @Summary List Withdrawals Requiring Admin Review (Admin only)
// @Tags Withdrawals
// @Produce json
// @Security BearerAuth
// @Param tenant_id query string false "Optional Tenant UUID filter"
// @Param limit query int false "Pagination limit"
// @Param offset query int false "Pagination offset"
// @Success 200 {object} response.ResponseModel "Needs review withdrawals retrieved"
// @Router /withdrawals/admin/needs-review [get]
func (h *WithdrawalHandler) ListNeedsReview(ctx *fiber.Ctx) error {
	var tenantID *uuid.UUID
	if rawTID := ctx.Query("tenant_id"); rawTID != "" {
		parsed, err := uuid.Parse(rawTID)
		if err == nil {
			tenantID = &parsed
		}
	}

	limit := ctx.QueryInt("limit", 20)
	offset := ctx.QueryInt("offset", 0)

	items, total, err := h.walletSvc.ListNeedsReviewWithdrawals(ctx.UserContext(), tenantID, limit, offset)
	if err != nil {
		return response.InternalError(ctx, "failed to list needs review withdrawals", err)
	}

	return response.Success(ctx, fiber.StatusOK, "needs review withdrawals retrieved", dto.WithdrawalListResponse{
		Total: total,
		Items: items,
	})
}

// ReviewWithdrawal godoc
// @Summary Admin Review and Decide Pending/Timeout Withdrawal (Admin only)
// @Tags Withdrawals
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Withdrawal UUID"
// @Param request body dto.AdminReviewWithdrawalRequest true "Review decision payload"
// @Success 200 {object} response.ResponseModel "Withdrawal reviewed"
// @Router /withdrawals/{id}/review [post]
func (h *WithdrawalHandler) ReviewWithdrawal(ctx *fiber.Ctx) error {
	wID, err := uuid.Parse(ctx.Params("id"))
	if err != nil {
		return response.BadRequest(ctx, "invalid withdrawal id")
	}

	var body dto.AdminReviewWithdrawalRequest
	if err := ctx.BodyParser(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	adminUUID := uuid.New()
	if caller, ok := ctx.Locals("caller").(*security.CallerClaims); ok && caller != nil && caller.AdminID != "" {
		if parsed, errParse := uuid.Parse(caller.AdminID); errParse == nil {
			adminUUID = parsed
		}
	}

	w, err := h.walletSvc.AdminReviewWithdrawal(ctx.UserContext(), wID, adminUUID, body.Approve, body.Reason)
	if err != nil {
		return response.Error(ctx, fiber.StatusBadRequest, err.Error(), err)
	}

	return response.Success(ctx, fiber.StatusOK, "withdrawal reviewed successfully", w)
}
