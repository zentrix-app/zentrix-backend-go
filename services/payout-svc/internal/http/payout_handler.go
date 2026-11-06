package http

import (
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/service"
)

type PayoutHandler struct {
	payoutSvc service.PayoutService
	chainMode string
	logger    logger.Logger
}

func NewPayoutHandler(svc service.PayoutService, chainMode string, log logger.Logger) *PayoutHandler {
	return &PayoutHandler{
		payoutSvc: svc,
		chainMode: chainMode,
		logger:    log,
	}
}

// HealthCheck handles GET /health and /api/v1/payouts/health
// @Summary Payout Service Health
// @Description Health check and service readiness probe for the payout service
// @Tags System
// @Produce json
// @Success 200 {object} response.ResponseModel{data=entity.PayoutHealthResponse} "payout service is healthy"
// @Router /health [get]
func (h *PayoutHandler) HealthCheck(c echo.Context) error {
	return response.Success(c, http.StatusOK, "payout service is healthy", entity.PayoutHealthResponse{
		Service:       "payout-svc",
		Status:        "UP",
		Timestamp:     time.Now().UTC().Format(time.RFC3339),
		ChainMode:     h.chainMode,
		TrackedPayout: h.payoutSvc.GetTrackedCount(),
	})
}

// GetHotWalletBalance handles GET /api/v1/payouts/hot-wallet/balance
// @Summary Get Hot Wallet Balance
// @Description Query current native gas (BNB) and USDT liquidity in the BSC hot wallet.
// @Tags Payouts
// @Produce json
// @Security BearerAuth
// @Success 200 {object} response.ResponseModel{data=entity.HotWalletBalanceResponse} "hot wallet balance retrieved"
// @Failure 401 {object} response.ResponseModel "Admin token required"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /payouts/hot-wallet/balance [get]
func (h *PayoutHandler) GetHotWalletBalance(c echo.Context) error {
	balance, err := h.payoutSvc.GetHotWalletBalance(c.Request().Context())
	if err != nil {
		return response.InternalError(c, "failed to query hot wallet balance", err)
	}
	return response.Success(c, http.StatusOK, "hot wallet balance retrieved", balance)
}

// GetPayoutStatus handles GET /api/v1/payouts/:withdrawal_id
// @Summary Get Payout Transaction Status
// @Description Query on-chain broadcast and confirmation status for a withdrawal transaction.
// @Tags Payouts
// @Produce json
// @Security BearerAuth
// @Param withdrawal_id path string true "Withdrawal UUID" default(a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11)
// @Success 200 {object} response.ResponseModel{data=entity.TrackedPayout} "payout transaction status retrieved"
// @Failure 400 {object} response.ResponseModel "Invalid withdrawal_id"
// @Failure 401 {object} response.ResponseModel "Authentication required"
// @Failure 403 {object} response.ResponseModel "Forbidden - IDOR ownership mismatch"
// @Failure 404 {object} response.ResponseModel "Payout transaction not found"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /payouts/{withdrawal_id} [get]
func (h *PayoutHandler) GetPayoutStatus(c echo.Context) error {
	caller, ok := middleware.GetCaller(c.Request().Context())
	if !ok || caller == nil {
		return response.Unauthorized(c, "Authorization header required")
	}

	idStr := c.Param("withdrawal_id")
	withdrawalID, err := uuid.Parse(idStr)
	if err != nil {
		return response.BadRequest(c, "invalid withdrawal_id")
	}

	payout, err := h.payoutSvc.GetPayoutStatus(c.Request().Context(), withdrawalID)
	if err != nil {
		if errors.Is(err, repository.ErrPayoutNotFound) {
			return response.NotFound(c, "payout transaction not found")
		}
		return response.InternalError(c, "failed to query payout transaction", err)
	}

	// IDOR Protection: regular users can only access their own payout transaction
	if !caller.IsAdmin {
		if caller.TenantID != payout.TenantID || caller.TenantUserID != payout.TenantUserID {
			return response.Forbidden(c, "access denied: you do not own this payout transaction")
		}
	}

	return response.Success(c, http.StatusOK, "payout transaction status retrieved", payout)
}

// RetryPayout handles POST /api/v1/payouts/:withdrawal_id/retry
// @Summary Retry Payout Broadcast
// @Description Manually re-broadcast a failed or stuck payout transaction to the blockchain.
// @Tags Payouts
// @Produce json
// @Security BearerAuth
// @Param withdrawal_id path string true "Withdrawal UUID" default(a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11)
// @Success 200 {object} response.ResponseModel{data=entity.RetryPayoutResponse} "payout re-broadcast initiated"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 401 {object} response.ResponseModel "Admin token required"
// @Failure 404 {object} response.ResponseModel "Payout transaction not found"
// @Router /payouts/{withdrawal_id}/retry [post]
func (h *PayoutHandler) RetryPayout(c echo.Context) error {
	idStr := c.Param("withdrawal_id")
	withdrawalID, err := uuid.Parse(idStr)
	if err != nil {
		return response.BadRequest(c, "invalid withdrawal_id")
	}

	if err := h.payoutSvc.RetryPayout(c.Request().Context(), withdrawalID); err != nil {
		if errors.Is(err, repository.ErrPayoutNotFound) {
			return response.NotFound(c, "payout transaction not found")
		}
		return response.BadRequest(c, err.Error())
	}

	return response.Success(c, http.StatusOK, "payout re-broadcast initiated", entity.RetryPayoutResponse{
		WithdrawalID: withdrawalID,
		Status:       contracts.WithdrawalStatusBroadcast,
	})
}
