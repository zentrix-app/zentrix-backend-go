package controller

import (
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

type TreeController struct {
	logger      logger.Logger
	treeService service.TreeService
}

func NewTreeController(log logger.Logger, treeService service.TreeService) *TreeController {
	return &TreeController{
		logger:      log,
		treeService: treeService,
	}
}

// CreateF0 handles POST /api/v1/wallet/tree/f0 (Admin creates master F0 for a broker).
func (c *TreeController) CreateF0(ctx *fiber.Ctx) error {
	var body struct {
		TenantID     string `json:"tenant_id"`
		UserID       uint64 `json:"user_id"`
		ExternalUUID string `json:"external_uuid"`
		ReferralCode string `json:"referral_code"`
	}
	if err := ctx.BodyParser(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	tID, err := uuid.Parse(body.TenantID)
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_id")
	}
	if body.ExternalUUID == "" || body.ReferralCode == "" {
		return response.BadRequest(ctx, "external_uuid and referral_code are required")
	}

	f0, err := c.treeService.CreateF0(ctx.UserContext(), tID, body.UserID, body.ExternalUUID, body.ReferralCode)
	if err != nil {
		return response.Error(ctx, fiber.StatusBadRequest, err.Error(), err)
	}

	return response.Success(ctx, fiber.StatusCreated, "F0 master IB created", f0)
}

// RegisterTrader handles POST /api/v1/wallet/tree/register-trader.
func (c *TreeController) RegisterTrader(ctx *fiber.Ctx) error {
	var body struct {
		TenantID     string `json:"tenant_id"`
		UserID       uint64 `json:"user_id"`
		ExternalUUID string `json:"external_uuid"`
	}
	if err := ctx.BodyParser(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	tID, err := uuid.Parse(body.TenantID)
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_id")
	}

	tu, err := c.treeService.RegisterTrader(ctx.UserContext(), tID, body.UserID, body.ExternalUUID)
	if err != nil {
		return response.Error(ctx, fiber.StatusBadRequest, err.Error(), err)
	}

	return response.Success(ctx, fiber.StatusOK, "trader registered in tenant", tu)
}

// LinkReferral handles POST /api/v1/wallet/tree/link.
func (c *TreeController) LinkReferral(ctx *fiber.Ctx) error {
	var body struct {
		TenantID     string `json:"tenant_id"`
		TenantUserID string `json:"tenant_user_id"`
		ReferralCode string `json:"referral_code"`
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

	linkedUser, err := c.treeService.LinkReferral(ctx.UserContext(), tID, tuID, body.ReferralCode)
	if err != nil {
		return response.Error(ctx, fiber.StatusBadRequest, err.Error(), err)
	}

	return response.Success(ctx, fiber.StatusOK, "referral link successful", linkedUser)
}

// GetDownline handles GET /api/v1/wallet/tree/:tenantId/:tenantUserId.
func (c *TreeController) GetDownline(ctx *fiber.Ctx) error {
	tID, err := uuid.Parse(ctx.Params("tenantId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenantId")
	}
	tuID, err := uuid.Parse(ctx.Params("tenantUserId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenantUserId")
	}

	viewer, downlines, err := c.treeService.GetDownline(ctx.UserContext(), tID, tuID)
	if err != nil {
		return response.Error(ctx, fiber.StatusForbidden, err.Error(), err)
	}

	return response.Success(ctx, fiber.StatusOK, "downline retrieved", fiber.Map{
		"viewer":    viewer,
		"downlines": downlines,
	})
}
