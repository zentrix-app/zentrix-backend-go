package http

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	coremw "github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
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
func (h *WithdrawalHandler) RequestWithdrawal(ctx echo.Context) error {
	var body dto.RequestWithdrawalRequest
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
	amount, err := decimal.NewFromString(body.Amount)
	if err != nil {
		return response.BadRequest(ctx, "invalid amount")
	}

	w, err := h.walletSvc.RequestWithdrawal(ctx.Request().Context(), service.RequestWithdrawalCommand{
		TenantID:       tID,
		TenantUserID:   tuID,
		UserWalletID:   uwID,
		Amount:         amount,
		IdempotencyKey: body.IdempotencyKey,
		WalletAddress:  body.WalletAddress,
	})
	if err != nil {
		return response.Error(ctx, http.StatusBadRequest, err.Error(), err)
	}

	return response.Success(ctx, http.StatusCreated, "withdrawal requested", w)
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
// @Failure 403 {object} response.ResponseModel "Admin identity required"
// @Router /withdrawals/{id}/confirm [post]
func (h *WithdrawalHandler) ConfirmWithdrawal(ctx echo.Context) error {
	wID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		return response.BadRequest(ctx, "invalid withdrawal id")
	}

	var body dto.ConfirmWithdrawalRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	adminID, ok := reviewerID(ctx)
	if !ok {
		return response.Forbidden(ctx, "admin identity required")
	}

	w, err := h.walletSvc.AdminConfirmWithdrawal(ctx.Request().Context(), wID, body.BlockNumber, body.TxHash, adminID)
	if err != nil {
		return settlementError(ctx, err)
	}

	return response.Success(ctx, http.StatusOK, "withdrawal confirmed", w)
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
// @Failure 403 {object} response.ResponseModel "Admin identity required"
// @Router /withdrawals/{id}/fail [post]
func (h *WithdrawalHandler) FailWithdrawal(ctx echo.Context) error {
	wID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		return response.BadRequest(ctx, "invalid withdrawal id")
	}

	var body dto.FailWithdrawalRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	adminID, ok := reviewerID(ctx)
	if !ok {
		return response.Forbidden(ctx, "admin identity required")
	}

	w, err := h.walletSvc.AdminFailWithdrawal(ctx.Request().Context(), wID, body.Reason, adminID)
	if err != nil {
		return settlementError(ctx, err)
	}

	return response.Success(ctx, http.StatusOK, "withdrawal failed and refunded", w)
}

// ListWithdrawals godoc
// @Summary List User Withdrawals
// @Description Returns paginated withdrawal history for the authenticated user or specified tenant user.
// @Tags Withdrawals
// @Produce json
// @Security BearerAuth
// @Param tenantId query string false "Tenant UUID (Admin or own tenant)"
// @Param tenantUserId query string false "Tenant User UUID (Admin or own tenant user)"
// @Param limit query int false "Pagination limit (default 20, max 100)"
// @Param offset query int false "Pagination offset (default 0)"
// @Success 200 {object} response.ResponseModel "Withdrawals retrieved"
// @Router /withdrawals [get]
func (h *WithdrawalHandler) ListWithdrawals(ctx echo.Context) error {
	caller, _ := ctx.Get(coremw.LocalsCaller).(*security.CallerClaims)
	if caller == nil {
		return response.Unauthorized(ctx, "Authentication required")
	}

	var tenantID uuid.UUID
	var tenantUserID uuid.UUID

	// Admins can inspect any user's withdrawals via query/route params; regular users are scoped to self.
	if caller.IsAdmin {
		rawTenant := ctx.QueryParam("tenant_id")
		if rawTenant == "" {
			rawTenant = ctx.Param("tenantId")
		}
		rawTU := ctx.QueryParam("tenant_user_id")
		if rawTU == "" {
			rawTU = ctx.Param("tenantUserId")
		}
		if rawTenant != "" {
			var err error
			tenantID, err = uuid.Parse(rawTenant)
			if err != nil {
				return response.BadRequest(ctx, "invalid tenant_id")
			}
		}
		if rawTU != "" {
			var err error
			tenantUserID, err = uuid.Parse(rawTU)
			if err != nil {
				return response.BadRequest(ctx, "invalid tenant_user_id")
			}
		}
	} else {
		tenantID = caller.TenantID
		tenantUserID = caller.TenantUserID

		// IDOR check: if params were supplied, must match own caller
		if pTenant := ctx.Param("tenantId"); pTenant != "" {
			if parsed, err := uuid.Parse(pTenant); err != nil || parsed != caller.TenantID {
				return response.Forbidden(ctx, "access denied: token is not valid for this tenant")
			}
		}
		if pTU := ctx.Param("tenantUserId"); pTU != "" {
			if parsed, err := uuid.Parse(pTU); err != nil || parsed != caller.TenantUserID {
				return response.Forbidden(ctx, "access denied: you do not own this tenant account")
			}
		}
	}

	limit := 20
	if rawLimit := ctx.QueryParam("limit"); rawLimit != "" {
		if val, err := strconv.Atoi(rawLimit); err == nil && val > 0 {
			limit = val
		}
	}
	offset := 0
	if rawOffset := ctx.QueryParam("offset"); rawOffset != "" {
		if val, err := strconv.Atoi(rawOffset); err == nil && val >= 0 {
			offset = val
		}
	}

	withdrawals, err := h.walletSvc.ListWithdrawals(ctx.Request().Context(), tenantID, tenantUserID, limit, offset)
	if err != nil {
		return response.InternalError(ctx, "failed to list withdrawals", err)
	}

	return response.Success(ctx, http.StatusOK, "withdrawals retrieved", withdrawals)
}

// settlementError maps admin settlement errors without leaking database details.
func settlementError(ctx echo.Context, err error) error {
	switch {
	case errors.Is(err, service.ErrWithdrawalNotSettleable):
		return response.Conflict(ctx, err.Error())
	case errors.Is(err, repository.ErrWithdrawalNotFound):
		return response.NotFound(ctx, "withdrawal not found")
	}
	return response.InternalError(ctx, "failed to settle withdrawal", err)
}

// reviewerID returns the admin from the access token, recorded as withdrawals.reviewed_by.
func reviewerID(c echo.Context) (uuid.UUID, bool) {
	caller, _ := c.Get(coremw.LocalsCaller).(*security.CallerClaims)
	if caller == nil || !caller.IsAdmin {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(caller.AdminID)
	return id, err == nil
}
