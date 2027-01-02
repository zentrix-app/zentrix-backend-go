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

// PlatformHandler serves the super admin's changes to Zentrix's fee and wallet; admin-svc serves the lists.
type PlatformHandler struct {
	svc *service.PlatformService
}

func NewPlatformHandler(svc *service.PlatformService) *PlatformHandler {
	return &PlatformHandler{svc: svc}
}

// SetPlatformFee godoc
// @Summary Set Platform Fee Per Lot (SUPER_ADMIN)
// @Description Applies to trades closed from now on; closed trades keep their rate however late they arrive. Symbol * is the broker's default, a symbol with rate 0 is free. Sending the current rate again changes nothing.
// @Tags Platform Fee
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param request body dto.PlatformFeeRequest true "Rate"
// @Success 200 {object} response.ResponseModel{data=entity.PlatformFeeRate} "Rate saved"
// @Failure 400 {object} response.ResponseModel "Bad request or invalid_platform_fee_rate"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "tenant_not_found"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Router /platform-fees/{tenantId} [put]
func (h *PlatformHandler) SetPlatformFee(ctx echo.Context) error {
	tenantID, adminID, handled, err := feeTarget(ctx)
	if handled {
		return err
	}
	var body dto.PlatformFeeRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}
	usdPerLot, err := decimal.NewFromString(body.UsdPerLot)
	if err != nil {
		return response.BadRequest(ctx, "invalid usd_per_lot")
	}
	rate, err := h.svc.SetRate(ctx.Request().Context(), tenantID, body.Symbol, usdPerLot, adminID)
	if err != nil {
		return adminActionError(ctx, err, "failed to save the platform fee")
	}
	return response.Success(ctx, http.StatusOK, "platform fee saved", rate)
}

// EndPlatformFee godoc
// @Summary End Platform Fee Of A Symbol (SUPER_ADMIN)
// @Description Trades closed from now on use the broker's default rate; without the default (symbol *) they are free.
// @Tags Platform Fee
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param symbol query string true "Symbol or *"
// @Success 200 {object} response.ResponseModel "Rate ended"
// @Failure 400 {object} response.ResponseModel "Invalid id or invalid_platform_fee_rate"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "platform_fee_rate_not_found"
// @Router /platform-fees/{tenantId} [delete]
func (h *PlatformHandler) EndPlatformFee(ctx echo.Context) error {
	tenantID, adminID, handled, err := feeTarget(ctx)
	if handled {
		return err
	}
	if err := h.svc.EndRate(ctx.Request().Context(), tenantID, ctx.QueryParam("symbol"), adminID); err != nil {
		return adminActionError(ctx, err, "failed to end the platform fee")
	}
	return response.Success(ctx, http.StatusOK, "platform fee ended", nil)
}

// RecordPlatformTransfer godoc
// @Summary Record Transfer To Zentrix's Wallet (SUPER_ADMIN)
// @Description The server moves no money: it records USDT somebody already sent from the treasury to Zentrix's own wallet and lowers the platform balance.
// @Tags Platform Fee
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.PlatformTransferRequest true "Transfer"
// @Success 201 {object} response.ResponseModel{data=entity.PlatformTransfer} "Transfer recorded"
// @Failure 400 {object} response.ResponseModel "Bad request, invalid_platform_transfer or invalid_note"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 409 {object} response.ResponseModel "platform_balance_too_low or duplicate_tx_hash"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Router /platform-transfers [post]
func (h *PlatformHandler) RecordPlatformTransfer(ctx echo.Context) error {
	adminID, ok := reviewerID(ctx)
	if !ok {
		return response.Forbidden(ctx, "admin identity required")
	}
	var body dto.PlatformTransferRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}
	amount, err := decimal.NewFromString(body.Amount)
	if err != nil {
		return response.BadRequest(ctx, "invalid amount")
	}
	at, err := time.Parse(time.RFC3339, body.TransferredAt)
	if err != nil {
		return response.BadRequest(ctx, "transferred_at must be an RFC3339 time")
	}
	transfer, err := h.svc.RecordTransfer(ctx.Request().Context(), service.PlatformTransferCommand{
		Amount: amount, ToAddress: body.ToAddress, TxHash: body.TxHash, TransferredAt: at, Note: body.Note, AdminID: adminID,
	})
	if err != nil {
		return adminActionError(ctx, err, "failed to record the transfer")
	}
	return response.Success(ctx, http.StatusCreated, "transfer recorded", transfer)
}

// VoidPlatformTransfer godoc
// @Summary Void Transfer To Zentrix's Wallet (SUPER_ADMIN)
// @Description Takes back a mistyped transfer: the row stays with the reason and the balance rises again. Its transaction hash can then be recorded anew.
// @Tags Platform Fee
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Transfer UUID"
// @Param request body dto.AdminReasonRequest true "Reason"
// @Success 200 {object} response.ResponseModel{data=entity.PlatformTransfer} "Transfer voided"
// @Failure 400 {object} response.ResponseModel "Invalid id or invalid_reason"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "platform_transfer_not_found"
// @Failure 409 {object} response.ResponseModel "platform_transfer_voided"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Router /platform-transfers/{id}/void [post]
func (h *PlatformHandler) VoidPlatformTransfer(ctx echo.Context) error {
	id, adminID, handled, err := adminTarget(ctx)
	if handled {
		return err
	}
	var body dto.AdminReasonRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}
	transfer, err := h.svc.VoidTransfer(ctx.Request().Context(), id, body.Reason, adminID)
	if err != nil {
		return adminActionError(ctx, err, "failed to void the transfer")
	}
	return response.Success(ctx, http.StatusOK, "transfer voided", transfer)
}

// feeTarget parses the :tenantId of a rate change; handled means a response was written.
func feeTarget(ctx echo.Context) (tenantID, adminID uuid.UUID, handled bool, err error) {
	tenantID, pErr := uuid.Parse(ctx.Param("tenantId"))
	if pErr != nil {
		return tenantID, adminID, true, response.BadRequest(ctx, "invalid tenantId")
	}
	adminID, ok := reviewerID(ctx)
	if !ok {
		return tenantID, adminID, true, response.Forbidden(ctx, "admin identity required")
	}
	return tenantID, adminID, false, nil
}
