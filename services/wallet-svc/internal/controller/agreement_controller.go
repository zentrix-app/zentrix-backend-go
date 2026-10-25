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

type AgreementController struct {
	logger       logger.Logger
	agreementSvc service.AgreementService
}

func NewAgreementController(log logger.Logger, agreementSvc service.AgreementService) *AgreementController {
	return &AgreementController{
		logger:       log,
		agreementSvc: agreementSvc,
	}
}

// SetR1 handles POST /api/v1/wallet/agreements/r1 (F0 sets % for F1).
func (c *AgreementController) SetR1(ctx *fiber.Ctx) error {
	var body dto.SetR1Request
	if err := ctx.BodyParser(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	tID, err := uuid.Parse(body.TenantID)
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_id")
	}
	f0ID, err := uuid.Parse(body.F0TenantUserID)
	if err != nil {
		return response.BadRequest(ctx, "invalid f0_tenant_user_id")
	}
	f1ID, err := uuid.Parse(body.F1TenantUserID)
	if err != nil {
		return response.BadRequest(ctx, "invalid f1_tenant_user_id")
	}
	rate, err := decimal.NewFromString(body.Rate)
	if err != nil {
		return response.BadRequest(ctx, "invalid rate")
	}

	ag, err := c.agreementSvc.SetR1(ctx.UserContext(), tID, f0ID, f1ID, rate)
	if err != nil {
		return response.Error(ctx, fiber.StatusBadRequest, err.Error(), err)
	}

	return response.Success(ctx, fiber.StatusOK, "R1 agreement set successfully", ag)
}

// SetR2 godoc
// @Summary Set R2 Commission Agreement (F1 -> F2)
// @Description F1 sets common commission percentage for all downline F2s.
// @Tags Agreements
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.SetR2Request true "R2 Agreement Payload"
// @Success 200 {object} response.ResponseModel "R2 set successfully"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Router /agreements/r2 [post]
func (c *AgreementController) SetR2(ctx *fiber.Ctx) error {
	var body dto.SetR2Request
	if err := ctx.BodyParser(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	tID, err := uuid.Parse(body.TenantID)
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_id")
	}
	f1ID, err := uuid.Parse(body.F1TenantUserID)
	if err != nil {
		return response.BadRequest(ctx, "invalid f1_tenant_user_id")
	}
	rate, err := decimal.NewFromString(body.Rate)
	if err != nil {
		return response.BadRequest(ctx, "invalid rate")
	}

	ag, err := c.agreementSvc.SetR2(ctx.UserContext(), tID, f1ID, rate)
	if err != nil {
		return response.Error(ctx, fiber.StatusBadRequest, err.Error(), err)
	}

	return response.Success(ctx, fiber.StatusOK, "R2 agreement set successfully", ag)
}

// GetCurrentR1 godoc
// @Summary Get Current R1 Agreement
// @Tags Agreements
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param f0Id path string true "F0 Tenant User UUID"
// @Param f1Id path string true "F1 Tenant User UUID"
// @Success 200 {object} response.ResponseModel "Current R1 agreement"
// @Failure 404 {object} response.ResponseModel "Not found"
// @Router /agreements/r1/{tenantId}/{f0Id}/{f1Id} [get]
func (c *AgreementController) GetCurrentR1(ctx *fiber.Ctx) error {
	tID, err := uuid.Parse(ctx.Params("tenantId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenantId")
	}
	f0ID, err := uuid.Parse(ctx.Params("f0Id"))
	if err != nil {
		return response.BadRequest(ctx, "invalid f0Id")
	}
	f1ID, err := uuid.Parse(ctx.Params("f1Id"))
	if err != nil {
		return response.BadRequest(ctx, "invalid f1Id")
	}

	ag, err := c.agreementSvc.GetCurrentR1(ctx.UserContext(), tID, f0ID, f1ID)
	if err != nil {
		return response.Error(ctx, fiber.StatusNotFound, err.Error(), err)
	}

	return response.Success(ctx, fiber.StatusOK, "current R1 agreement", ag)
}

// GetCurrentR2 godoc
// @Summary Get Current R2 Agreement
// @Tags Agreements
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param f1Id path string true "F1 Tenant User UUID"
// @Success 200 {object} response.ResponseModel "Current R2 agreement"
// @Failure 404 {object} response.ResponseModel "Not found"
// @Router /agreements/r2/{tenantId}/{f1Id} [get]
func (c *AgreementController) GetCurrentR2(ctx *fiber.Ctx) error {
	tID, err := uuid.Parse(ctx.Params("tenantId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenantId")
	}
	f1ID, err := uuid.Parse(ctx.Params("f1Id"))
	if err != nil {
		return response.BadRequest(ctx, "invalid f1Id")
	}

	ag, err := c.agreementSvc.GetCurrentR2(ctx.UserContext(), tID, f1ID)
	if err != nil {
		return response.Error(ctx, fiber.StatusNotFound, err.Error(), err)
	}

	return response.Success(ctx, fiber.StatusOK, "current R2 agreement", ag)
}

// ListHistory godoc
// @Summary List Agreement Rate History
// @Tags Agreements
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param parentTenantUserId path string true "Parent Tenant User UUID"
// @Success 200 {object} response.ResponseModel "Agreement history retrieved"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Router /agreements/history/{tenantId}/{parentTenantUserId} [get]
func (c *AgreementController) ListHistory(ctx *fiber.Ctx) error {
	tID, err := uuid.Parse(ctx.Params("tenantId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenantId")
	}
	parentID, err := uuid.Parse(ctx.Params("parentTenantUserId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid parentTenantUserId")
	}

	list, err := c.agreementSvc.ListAgreementHistory(ctx.UserContext(), tID, parentID)
	if err != nil {
		return response.InternalError(ctx, "list agreement history failed", err)
	}

	return response.Success(ctx, fiber.StatusOK, "agreement history retrieved", list)
}
