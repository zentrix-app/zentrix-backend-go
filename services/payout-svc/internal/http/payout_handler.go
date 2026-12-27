package http

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"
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

// ledgerWindow is how far back the service ledger goes without since.
const ledgerWindow = 90 * 24 * time.Hour

type PayoutHandler struct {
	payoutSvc   service.PayoutService
	chainMode   string
	ledgerToken string
	logger      logger.Logger
}

func NewPayoutHandler(svc service.PayoutService, chainMode, ledgerToken string, log logger.Logger) *PayoutHandler {
	return &PayoutHandler{
		payoutSvc:   svc,
		chainMode:   chainMode,
		ledgerToken: ledgerToken,
		logger:      log,
	}
}

func (h *PayoutHandler) requireLedgerToken(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		if h.ledgerToken == "" {
			return response.NotFound(c, "not found")
		}
		got := sha256.Sum256([]byte(strings.TrimPrefix(c.Request().Header.Get("Authorization"), "Bearer ")))
		want := sha256.Sum256([]byte(h.ledgerToken))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			return response.Unauthorized(c, "invalid service token")
		}
		return next(c)
	}
}

// GetLedger handles GET /api/v1/payouts/service/ledger
// @Summary Signed payouts for vault-watchdog
// @Description Every payout signed since the given time, by vault payout id. Needs Bearer PAYOUT_LEDGER_TOKEN; the body is not wrapped in data.
// @Tags Payouts
// @Produce json
// @Security BearerAuth
// @Param since query string false "RFC 3339 time, default 90 days ago"
// @Success 200 {object} entity.PayoutLedger
// @Failure 400 {object} response.ResponseModel "Invalid since"
// @Failure 401 {object} response.ResponseModel "Invalid service token"
// @Failure 404 {object} response.ResponseModel "PAYOUT_LEDGER_TOKEN is not set"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /payouts/service/ledger [get]
func (h *PayoutHandler) GetLedger(c echo.Context) error {
	since := time.Now().Add(-ledgerWindow)
	if raw := c.QueryParam("since"); raw != "" {
		var err error
		if since, err = time.Parse(time.RFC3339, raw); err != nil {
			return response.BadRequest(c, "since must be an RFC 3339 time")
		}
	}
	ledger, err := h.payoutSvc.Ledger(c.Request().Context(), since)
	if err != nil {
		return response.InternalError(c, "failed to read the payout ledger", err)
	}
	return c.JSON(http.StatusOK, ledger)
}

// HealthCheck handles GET /health
// @Summary Payout Service Health
// @Description Health check and service readiness probe for the payout service. Served at /health, without the /api/v1 prefix.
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
// @Description The hot wallet's native gas (BNB), the USDT the vault can still pay, and the number of payouts in progress. For admins who see every tenant.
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
// @Description Query on-chain broadcast and confirmation status for a withdrawal transaction. QUEUED is unsigned and carries queue_reason (DAILY_LIMIT, VAULT_FUNDS, VAULT_PAUSED) and next_attempt_at.
// @Tags Payouts
// @Produce json
// @Security BearerAuth
// @Param withdrawal_id path string true "Withdrawal UUID" default(a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11)
// @Success 200 {object} response.ResponseModel{data=entity.TrackedPayout} "payout transaction status retrieved"
// @Failure 400 {object} response.ResponseModel "Invalid withdrawal_id"
// @Failure 401 {object} response.ResponseModel "Authentication required"
// @Failure 403 {object} response.ResponseModel "Tenant outside the admin's scope, or account suspended"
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
