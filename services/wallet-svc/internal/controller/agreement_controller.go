package controller

import (
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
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
	var body struct {
		TenantID       string `json:"tenant_id"`
		F0TenantUserID string `json:"f0_tenant_user_id"`
		F1TenantUserID string `json:"f1_tenant_user_id"`
		Rate           string `json:"rate"` // e.g. "70.00"
	}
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

// SetR2 handles POST /api/v1/wallet/agreements/r2 (F1 sets common % for all F2s).
func (c *AgreementController) SetR2(ctx *fiber.Ctx) error {
	var body struct {
		TenantID       string `json:"tenant_id"`
		F1TenantUserID string `json:"f1_tenant_user_id"`
		Rate           string `json:"rate"` // e.g. "40.00"
	}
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

// GetCurrentR1 handles GET /api/v1/wallet/agreements/r1/:tenantId/:f0Id/:f1Id.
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

// GetCurrentR2 handles GET /api/v1/wallet/agreements/r2/:tenantId/:f1Id.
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

// ListHistory handles GET /api/v1/wallet/agreements/history/:tenantId/:parentTenantUserId.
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
