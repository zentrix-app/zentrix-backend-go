package http

import (
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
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

// HealthCheck handles GET /health
// @Summary Payout Service Health
// @Description Health check and service readiness probe for the payout service
// @Tags System
// @Produce json
// @Success 200 {object} response.ResponseModel{data=entity.PayoutHealthResponse} "payout service is healthy"
// @Failure 503 {object} response.ResponseModel "Database unavailable"
// @Router /health [get]
func (h *PayoutHandler) HealthCheck(c echo.Context) error {
	active, err := h.payoutSvc.CountActive(c.Request().Context())
	if err != nil {
		return response.Error(c, http.StatusServiceUnavailable, "payout database unavailable", err)
	}
	return response.Success(c, http.StatusOK, "payout service is healthy", entity.PayoutHealthResponse{
		Service:       "payout-svc",
		Status:        "UP",
		Timestamp:     time.Now().UTC().Format(time.RFC3339),
		ChainMode:     h.chainMode,
		TrackedPayout: active,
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
// @Failure 403 {object} response.ResponseModel "Access to every tenant required"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /payouts/hot-wallet/balance [get]
func (h *PayoutHandler) GetHotWalletBalance(c echo.Context) error {
	// One wallet pays every tenant, so an operator limited to some of them may not see it.
	if !adminaccess.From(c).SeesAllTenants() {
		return response.Forbidden(c, "access to every tenant required")
	}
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
// @Failure 403 {object} response.ResponseModel "Tenant outside the admin's scope"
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

	// Same 404 as a missing payout, so users cannot probe other withdrawal IDs.
	if !caller.IsAdmin {
		if caller.TenantID != payout.TenantID || caller.TenantUserID != payout.TenantUserID {
			return response.NotFound(c, "payout transaction not found")
		}
	} else if !adminaccess.From(c).CanAccessTenant(payout.TenantID) {
		return response.Forbidden(c, "access denied: tenant outside your scope")
	}

	return response.Success(c, http.StatusOK, "payout transaction status retrieved", payout)
}
