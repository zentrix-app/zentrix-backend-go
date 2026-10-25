package controller

import (
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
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

// CreateF0 godoc
// @Summary Create Master IB (F0)
// @Description Admin endpoint to initialize a top-level IB under a tenant.
// @Tags Tree & Referrals
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.CreateF0Request true "F0 Creation Payload"
// @Success 201 {object} response.ResponseModel "F0 created"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Router /tree/f0 [post]
func (c *TreeController) CreateF0(ctx *fiber.Ctx) error {
	var body dto.CreateF0Request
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

// RegisterTrader godoc
// @Summary Register Trader in Tenant
// @Description Registers a trader under a broker tenant.
// @Tags Tree & Referrals
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.RegisterTraderRequest true "Register Trader Payload"
// @Success 200 {object} response.ResponseModel "Trader registered"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Router /tree/register-trader [post]
func (c *TreeController) RegisterTrader(ctx *fiber.Ctx) error {
	var body dto.RegisterTraderRequest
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

// LinkReferral godoc
// @Summary Link User to Referral Code
// @Description Binds a trader or IB to an upline using a referral code.
// @Tags Tree & Referrals
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.LinkReferralRequest true "Link Referral Payload"
// @Success 200 {object} response.ResponseModel "Referral linked"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Router /tree/link [post]
func (c *TreeController) LinkReferral(ctx *fiber.Ctx) error {
	var body dto.LinkReferralRequest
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

// GetDownline godoc
// @Summary Get Downline Tree
// @Description Retrieves downline tree hierarchy (transparent downwards, hiding upline).
// @Tags Tree & Referrals
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param tenantUserId path string true "Tenant User UUID"
// @Success 200 {object} response.ResponseModel "Downline retrieved"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Router /tree/{tenantId}/{tenantUserId} [get]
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
