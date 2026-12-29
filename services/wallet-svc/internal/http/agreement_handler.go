package http

import (
	"context"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

type AgreementHandler struct {
	logger       logger.Logger
	agreementSvc service.AgreementService
}

func NewAgreementHandler(log logger.Logger, agreementSvc service.AgreementService) *AgreementHandler {
	return &AgreementHandler{
		logger:       log,
		agreementSvc: agreementSvc,
	}
}

// SetR1 godoc
// @Summary Set R1 Commission Agreement (F0 -> F1) (member or SUPER_ADMIN)
// @Description F0 sets custom commission percentage for an assigned F1 partner: 0 to 100, at most 2 decimals. It replaces the current rate from now on; trades closed earlier keep the old one.
// @Tags Agreements
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.SetR1Request true "R1 Agreement Payload"
// @Success 200 {object} response.ResponseModel{data=entity.CommissionAgreement} "R1 agreement set successfully"
// @Failure 400 {object} response.ResponseModel "Bad request, invalid rate, or not an F0 and one of its F1s"
// @Failure 403 {object} response.ResponseModel "Another member's account, or an operator"
// @Failure 404 {object} response.ResponseModel "Tenant user not found"
// @Router /agreements/r1 [post]
func (h *AgreementHandler) SetR1(ctx echo.Context) error {
	var body dto.SetR1Request
	if err := ctx.Bind(&body); err != nil {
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
	if denied, err := denyForeignBody(ctx, tID, f0ID); denied {
		return err
	}
	f1ID, err := uuid.Parse(body.F1TenantUserID)
	if err != nil {
		return response.BadRequest(ctx, "invalid f1_tenant_user_id")
	}
	rate, err := decimal.NewFromString(body.Rate)
	if err != nil {
		return response.BadRequest(ctx, "invalid rate")
	}

	var ag *entity.CommissionAgreement
	err = withAudit(ctx, func(txCtx context.Context) (adminaccess.Entry, error) {
		var err error
		if ag, err = h.agreementSvc.SetR1(txCtx, tID, f0ID, f1ID, rate); err != nil {
			return adminaccess.Entry{}, err
		}
		return agreementAudit("agreement.set_r1", tID, f0ID, ag), nil
	})
	if err != nil {
		return requestError(ctx, http.StatusBadRequest, err)
	}

	return response.Success(ctx, http.StatusOK, "R1 agreement set successfully", ag)
}

// SetR2 godoc
// @Summary Set R2 Commission Agreement (F1 -> F2) (member or SUPER_ADMIN)
// @Description F1 sets common commission percentage for all downline F2s: 0 to 100, at most 2 decimals. It replaces the current rate from now on; trades closed earlier keep the old one.
// @Tags Agreements
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.SetR2Request true "R2 Agreement Payload"
// @Success 200 {object} response.ResponseModel{data=entity.CommissionAgreement} "R2 agreement set successfully"
// @Failure 400 {object} response.ResponseModel "Bad request, invalid rate, or the user is not an F1"
// @Failure 403 {object} response.ResponseModel "Another member's account, or an operator"
// @Failure 404 {object} response.ResponseModel "Tenant user not found"
// @Router /agreements/r2 [post]
func (h *AgreementHandler) SetR2(ctx echo.Context) error {
	var body dto.SetR2Request
	if err := ctx.Bind(&body); err != nil {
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
	if denied, err := denyForeignBody(ctx, tID, f1ID); denied {
		return err
	}
	rate, err := decimal.NewFromString(body.Rate)
	if err != nil {
		return response.BadRequest(ctx, "invalid rate")
	}

	var ag *entity.CommissionAgreement
	err = withAudit(ctx, func(txCtx context.Context) (adminaccess.Entry, error) {
		var err error
		if ag, err = h.agreementSvc.SetR2(txCtx, tID, f1ID, rate); err != nil {
			return adminaccess.Entry{}, err
		}
		return agreementAudit("agreement.set_r2", tID, f1ID, ag), nil
	})
	if err != nil {
		return requestError(ctx, http.StatusBadRequest, err)
	}

	return response.Success(ctx, http.StatusOK, "R2 agreement set successfully", ag)
}

// GetCurrentR1 godoc
// @Summary Get Current R1 Agreement
// @Description Readable by that F0, that F1 and admins of the tenant.
// @Tags Agreements
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param f0Id path string true "F0 Tenant User UUID"
// @Param f1Id path string true "F1 Tenant User UUID"
// @Success 200 {object} response.ResponseModel{data=entity.CommissionAgreement} "Current R1 agreement"
// @Failure 400 {object} response.ResponseModel "Invalid UUID"
// @Failure 403 {object} response.ResponseModel "Not a party to this agreement, or a tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "No agreement"
// @Router /agreements/r1/{tenantId}/{f0Id}/{f1Id} [get]
func (h *AgreementHandler) GetCurrentR1(ctx echo.Context) error {
	tID, err := uuid.Parse(ctx.Param("tenantId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenantId")
	}
	f0ID, err := uuid.Parse(ctx.Param("f0Id"))
	if err != nil {
		return response.BadRequest(ctx, "invalid f0Id")
	}
	f1ID, err := uuid.Parse(ctx.Param("f1Id"))
	if err != nil {
		return response.BadRequest(ctx, "invalid f1Id")
	}

	ag, err := h.agreementSvc.GetCurrentR1(ctx.Request().Context(), tID, f0ID, f1ID)
	if err != nil {
		return requestError(ctx, http.StatusNotFound, err)
	}

	return response.Success(ctx, http.StatusOK, "current R1 agreement", ag)
}

// GetCurrentR2 godoc
// @Summary Get Current R2 Agreement
// @Description Readable by that F1, its F0 and admins of the tenant.
// @Tags Agreements
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param f1Id path string true "F1 Tenant User UUID"
// @Success 200 {object} response.ResponseModel{data=entity.CommissionAgreement} "Current R2 agreement"
// @Failure 400 {object} response.ResponseModel "Invalid UUID"
// @Failure 403 {object} response.ResponseModel "Not a party to this agreement, or a tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "No agreement"
// @Router /agreements/r2/{tenantId}/{f1Id} [get]
func (h *AgreementHandler) GetCurrentR2(ctx echo.Context) error {
	tID, err := uuid.Parse(ctx.Param("tenantId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenantId")
	}
	f1ID, err := uuid.Parse(ctx.Param("f1Id"))
	if err != nil {
		return response.BadRequest(ctx, "invalid f1Id")
	}

	ag, err := h.agreementSvc.GetCurrentR2(ctx.Request().Context(), tID, f1ID)
	if err != nil {
		return requestError(ctx, http.StatusNotFound, err)
	}

	return response.Success(ctx, http.StatusOK, "current R2 agreement", ag)
}

// MyRates godoc
// @Summary Get My Rates
// @Description What the calling member may know about his own rates. An F2 gets no rate, only whether he earns and his recent USD per lot.
// @Tags Agreements
// @Produce json
// @Security BearerAuth
// @Success 200 {object} response.ResponseModel{data=dto.MyRatesResponse} "My rates"
// @Failure 403 {object} response.ResponseModel "Not a member"
// @Failure 404 {object} response.ResponseModel "Not found"
// @Router /agreements/mine [get]
func (h *AgreementHandler) MyRates(ctx echo.Context) error {
	tenantID, tenantUserID, ok := memberIDs(ctx)
	if !ok {
		return response.Forbidden(ctx, "only a member has rates")
	}
	rates, err := h.agreementSvc.MyRates(ctx.Request().Context(), tenantID, tenantUserID)
	if err != nil {
		return requestError(ctx, http.StatusNotFound, err)
	}
	return response.Success(ctx, http.StatusOK, "my rates", rates)
}

// ListHistory godoc
// @Summary List Agreement Rate History
// @Description Every rate the parent has set (R1 for an F0, R2 for an F1), newest first.
// @Tags Agreements
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param parentTenantUserId path string true "Parent Tenant User UUID"
// @Param limit query int false "Page limit (default 50, max 100)"
// @Param offset query int false "Page offset (default 0)"
// @Success 200 {object} response.ResponseModel{data=[]entity.CommissionAgreement} "Agreement history retrieved"
// @Failure 400 {object} response.ResponseModel "Invalid UUID"
// @Failure 403 {object} response.ResponseModel "Another member's account, or a tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "Tenant user not found"
// @Router /agreements/history/{tenantId}/{parentTenantUserId} [get]
func (h *AgreementHandler) ListHistory(ctx echo.Context) error {
	tID, err := uuid.Parse(ctx.Param("tenantId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenantId")
	}
	parentID, err := uuid.Parse(ctx.Param("parentTenantUserId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid parentTenantUserId")
	}

	limit, _ := strconv.Atoi(ctx.QueryParam("limit"))
	offset, _ := strconv.Atoi(ctx.QueryParam("offset"))

	list, err := h.agreementSvc.ListAgreementHistory(ctx.Request().Context(), tID, parentID, limit, offset)
	if err != nil {
		return response.InternalError(ctx, "list agreement history failed", err)
	}

	return response.Success(ctx, http.StatusOK, "agreement history retrieved", list)
}

func agreementAudit(action string, tenantID, parentID uuid.UUID, ag *entity.CommissionAgreement) adminaccess.Entry {
	return adminaccess.Entry{
		Action:     action,
		Category:   adminaccess.CategoryTenant,
		TenantID:   &tenantID,
		TargetType: "commission_agreement",
		TargetID:   ag.ID.String(),
		NewValue:   map[string]any{"parent_tenant_user_id": parentID, "child_tenant_user_id": ag.ChildTenantUserID, "rate": ag.Rate},
	}
}
