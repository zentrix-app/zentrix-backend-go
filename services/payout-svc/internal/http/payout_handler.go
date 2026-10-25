package http

import (
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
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
func (h *PayoutHandler) HealthCheck(c *fiber.Ctx) error {
	return response.Success(c, fiber.StatusOK, "payout service is healthy", fiber.Map{
		"service":        "payout-svc",
		"status":         "UP",
		"timestamp":      time.Now().UTC().Format(time.RFC3339),
		"chain_mode":     h.chainMode,
		"tracked_payout": h.payoutSvc.GetTrackedCount(),
	})
}

// GetHotWalletBalance handles GET /api/v1/payouts/hot-wallet/balance
func (h *PayoutHandler) GetHotWalletBalance(c *fiber.Ctx) error {
	balance, err := h.payoutSvc.GetHotWalletBalance(c.UserContext())
	if err != nil {
		return response.InternalError(c, "failed to query hot wallet balance", err)
	}
	return response.Success(c, fiber.StatusOK, "hot wallet balance retrieved", balance)
}

// GetPayoutStatus handles GET /api/v1/payouts/:withdrawal_id
func (h *PayoutHandler) GetPayoutStatus(c *fiber.Ctx) error {
	idStr := c.Params("withdrawal_id")
	withdrawalID, err := uuid.Parse(idStr)
	if err != nil {
		return response.BadRequest(c, "invalid withdrawal_id")
	}

	payout, err := h.payoutSvc.GetPayoutStatus(c.UserContext(), withdrawalID)
	if err != nil {
		return response.NotFound(c, "payout transaction not found")
	}

	return response.Success(c, fiber.StatusOK, "payout transaction status retrieved", payout)
}

// RetryPayout handles POST /api/v1/payouts/:withdrawal_id/retry
func (h *PayoutHandler) RetryPayout(c *fiber.Ctx) error {
	idStr := c.Params("withdrawal_id")
	withdrawalID, err := uuid.Parse(idStr)
	if err != nil {
		return response.BadRequest(c, "invalid withdrawal_id")
	}

	if err := h.payoutSvc.RetryPayout(c.UserContext(), withdrawalID); err != nil {
		return response.BadRequest(c, err.Error())
	}

	return response.Success(c, fiber.StatusOK, "payout re-broadcast initiated", fiber.Map{
		"withdrawal_id": withdrawalID,
		"status":        "BROADCAST",
	})
}
