package http

import (
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

// SettlementHandler serves the super admin's side of what brokers owe; admin-svc serves the lists.
type SettlementHandler struct {
	svc *service.SettlementAutomation
}

func NewSettlementHandler(svc *service.SettlementAutomation) *SettlementHandler {
	return &SettlementHandler{svc: svc}
}

// CreateSettlement godoc
// @Summary Create Broker Settlement (SUPER_ADMIN)
// @Description Takes every unsettled transaction of the tenant closed up to the end of cutoff_date (UTC), or until now when it is left out.
// @Tags Settlements
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.CreateSettlementRequest true "Settlement"
// @Success 201 {object} response.ResponseModel{data=entity.Settlement} "Settlement created"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Failure 422 {object} response.ResponseModel "cutoff_not_past or nothing_to_settle"
// @Router /settlements [post]
func (h *SettlementHandler) CreateSettlement(ctx echo.Context) error {
	var body dto.CreateSettlementRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}
	tenantID, err := uuid.Parse(body.TenantID)
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_id")
	}
	var cutoffDate *time.Time
	if body.CutoffDate != "" {
		day, err := time.Parse(time.DateOnly, body.CutoffDate)
		if err != nil {
			return response.BadRequest(ctx, "cutoff_date must be YYYY-MM-DD")
		}
		cutoffDate = &day
	}
	adminID, ok := reviewerID(ctx)
	if !ok {
		return response.Forbidden(ctx, "admin identity required")
	}
	settlement, err := h.svc.Create(ctx.Request().Context(), tenantID, cutoffDate, body.Note, adminID)
	if err != nil {
		return adminActionError(ctx, err, "failed to create settlement")
	}
	return response.Success(ctx, http.StatusCreated, "settlement created", settlement)
}

// AddPayment godoc
// @Summary Record Broker Payment (SUPER_ADMIN)
// @Description Only records the bank transfer; the held commission waits for the release. An amount above the outstanding one needs allow_overpaid.
// @Tags Settlements
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Settlement UUID"
// @Param request body dto.SettlementPaymentRequest true "Payment"
// @Success 200 {object} response.ResponseModel{data=entity.Settlement} "Payment recorded"
// @Failure 400 {object} response.ResponseModel "Bad request, invalid_payment or invalid_note"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "settlement_not_found"
// @Failure 409 {object} response.ResponseModel "duplicate_reference, payment_from_chain or settlement_not_open"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Failure 422 {object} response.ResponseModel "payment_above_outstanding"
// @Router /settlements/{id}/payments [post]
func (h *SettlementHandler) AddPayment(ctx echo.Context) error {
	id, adminID, handled, err := adminTarget(ctx)
	if handled {
		return err
	}
	var body dto.SettlementPaymentRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}
	amount, err := decimal.NewFromString(body.AmountUsd)
	if err != nil {
		return response.BadRequest(ctx, "invalid amount_usd")
	}
	paidAt, ok := parseOptionalTimeParam(body.PaidAt, false)
	if !ok || paidAt == nil {
		return response.BadRequest(ctx, "paid_at must be an RFC3339 time or YYYY-MM-DD")
	}
	settlement, err := h.svc.AddPayment(ctx.Request().Context(), service.SettlementPaymentCommand{
		SettlementID: id, Amount: amount, Reference: body.Reference, Note: body.Note, PaidAt: *paidAt, AdminID: adminID, AllowOverpaid: body.AllowOverpaid,
	})
	if err != nil {
		return adminActionError(ctx, err, "failed to record payment")
	}
	return response.Success(ctx, http.StatusOK, "payment recorded", settlement)
}

// VoidPayment godoc
// @Summary Void Broker Payment (SUPER_ADMIN)
// @Description Removes a mistyped payment while the settlement is open; the audit log keeps it.
// @Tags Settlements
// @Produce json
// @Security BearerAuth
// @Param id path string true "Settlement UUID"
// @Param paymentId path string true "Payment UUID"
// @Success 200 {object} response.ResponseModel{data=entity.Settlement} "Payment voided"
// @Failure 400 {object} response.ResponseModel "Invalid id"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "settlement_not_found or settlement_payment_not_found"
// @Failure 409 {object} response.ResponseModel "settlement_not_open or payment_from_chain"
// @Router /settlements/{id}/payments/{paymentId} [delete]
func (h *SettlementHandler) VoidPayment(ctx echo.Context) error {
	id, adminID, handled, err := adminTarget(ctx)
	if handled {
		return err
	}
	paymentID, err := uuid.Parse(ctx.Param("paymentId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid payment id")
	}
	settlement, err := h.svc.VoidPayment(ctx.Request().Context(), id, paymentID, adminID)
	if err != nil {
		return adminActionError(ctx, err, "failed to void payment")
	}
	return response.Success(ctx, http.StatusOK, "payment voided", settlement)
}

// ReleaseSettlement godoc
// @Summary Release Settlement (SUPER_ADMIN)
// @Description Approves the money received and makes the held commission available, once payments and credit cover the expected amount. When a broker statement of the settlement's days differs from the recorded trades, an override_reason is needed.
// @Tags Settlements
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Settlement UUID"
// @Param request body dto.ReleaseSettlementRequest false "Override"
// @Success 200 {object} response.ResponseModel{data=entity.Settlement} "Settlement released"
// @Failure 400 {object} response.ResponseModel "Invalid id or invalid_note"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "settlement_not_found"
// @Failure 409 {object} response.ResponseModel "settlement_underpaid, settlement_not_open or statement_mismatch (the message lists the days)"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Router /settlements/{id}/release [post]
func (h *SettlementHandler) ReleaseSettlement(ctx echo.Context) error {
	id, adminID, handled, err := adminTarget(ctx)
	if handled {
		return err
	}
	var body dto.ReleaseSettlementRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}
	settlement, err := h.svc.Release(ctx.Request().Context(), id, adminID, body.OverrideReason)
	if err != nil {
		return adminActionError(ctx, err, "failed to release settlement")
	}
	return response.Success(ctx, http.StatusOK, "settlement released", settlement)
}

// DeleteSettlement godoc
// @Summary Delete Settlement (SUPER_ADMIN)
// @Description Only an open settlement without payments; its transactions fall into the next one.
// @Tags Settlements
// @Produce json
// @Security BearerAuth
// @Param id path string true "Settlement UUID"
// @Success 200 {object} response.ResponseModel "Settlement deleted"
// @Failure 400 {object} response.ResponseModel "Invalid id"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "settlement_not_found"
// @Failure 409 {object} response.ResponseModel "settlement_has_payments or settlement_not_open"
// @Router /settlements/{id} [delete]
func (h *SettlementHandler) DeleteSettlement(ctx echo.Context) error {
	id, adminID, handled, err := adminTarget(ctx)
	if handled {
		return err
	}
	if err := h.svc.Delete(ctx.Request().Context(), id, adminID); err != nil {
		return adminActionError(ctx, err, "failed to delete settlement")
	}
	return response.Success(ctx, http.StatusOK, "settlement deleted", nil)
}

// adminTarget parses the :id of an admin action; handled means a response was written.
func adminTarget(ctx echo.Context) (id, adminID uuid.UUID, handled bool, err error) {
	id, pErr := uuid.Parse(ctx.Param("id"))
	if pErr != nil {
		return id, adminID, true, response.BadRequest(ctx, "invalid id")
	}
	adminID, ok := reviewerID(ctx)
	if !ok {
		return id, adminID, true, response.Forbidden(ctx, "admin identity required")
	}
	return id, adminID, false, nil
}
