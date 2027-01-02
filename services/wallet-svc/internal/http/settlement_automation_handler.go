package http

import (
	"net/http"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

// SetSettlementRule godoc
// @Summary Set How A Broker Is Settled (SUPER_ADMIN)
// @Description MANUAL, DAILY, WEEKLY, MONTHLY (a settlement is made after each period, an admin releases it) or REALTIME (made and released by the server once USDT read from the chain covers the trades).
// @Tags Settlements
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param request body dto.SettlementRuleRequest true "Rule"
// @Success 200 {object} response.ResponseModel{data=dto.SettlementRuleResponse} "Rule saved"
// @Failure 400 {object} response.ResponseModel "Invalid id or invalid_settlement_mode"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "tenant_not_found"
// @Failure 409 {object} response.ResponseModel "treasury_not_configured"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Router /settlement-rules/{tenantId} [put]
func (h *SettlementHandler) SetSettlementRule(ctx echo.Context) error {
	tenantID, err := uuid.Parse(ctx.Param("tenantId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenantId")
	}
	adminID, ok := reviewerID(ctx)
	if !ok {
		return response.Forbidden(ctx, "admin identity required")
	}
	var body dto.SettlementRuleRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}
	if err := h.svc.SetMode(ctx.Request().Context(), tenantID, entity.SettlementMode(body.Mode), adminID); err != nil {
		return adminActionError(ctx, err, "failed to save settlement rule")
	}
	return response.Success(ctx, http.StatusOK, "settlement rule saved", dto.SettlementRuleResponse{TenantID: tenantID, Mode: body.Mode})
}

// AddBrokerWallet godoc
// @Summary Register A Broker's Sending Wallet (SUPER_ADMIN)
// @Description USDT this address sends to the treasury counts as the broker's payment, including transfers received before.
// @Tags Settlements
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.BrokerWalletRequest true "Wallet"
// @Success 201 {object} response.ResponseModel{data=entity.BrokerWallet} "Wallet registered"
// @Failure 400 {object} response.ResponseModel "Bad request or invalid_broker_wallet"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "tenant_not_found"
// @Failure 409 {object} response.ResponseModel "broker_wallet_taken"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Router /broker-wallets [post]
func (h *SettlementHandler) AddBrokerWallet(ctx echo.Context) error {
	var body dto.BrokerWalletRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}
	tenantID, err := uuid.Parse(body.TenantID)
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_id")
	}
	adminID, ok := reviewerID(ctx)
	if !ok {
		return response.Forbidden(ctx, "admin identity required")
	}
	wallet, err := h.svc.AddWallet(ctx.Request().Context(), tenantID, body.Address, body.Label, adminID)
	if err != nil {
		return adminActionError(ctx, err, "failed to register broker wallet")
	}
	return response.Success(ctx, http.StatusCreated, "broker wallet registered", wallet)
}

// RemoveBrokerWallet godoc
// @Summary Remove A Broker's Sending Wallet (SUPER_ADMIN)
// @Description Later transfers from it are unknown again; money already received stays with the broker.
// @Tags Settlements
// @Produce json
// @Security BearerAuth
// @Param id path string true "Broker wallet UUID"
// @Success 200 {object} response.ResponseModel "Wallet removed"
// @Failure 400 {object} response.ResponseModel "Invalid id"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "broker_wallet_not_found"
// @Router /broker-wallets/{id} [delete]
func (h *SettlementHandler) RemoveBrokerWallet(ctx echo.Context) error {
	id, adminID, handled, err := adminTarget(ctx)
	if handled {
		return err
	}
	if err := h.svc.RemoveWallet(ctx.Request().Context(), id, adminID); err != nil {
		return adminActionError(ctx, err, "failed to remove broker wallet")
	}
	return response.Success(ctx, http.StatusOK, "broker wallet removed", nil)
}

// IgnoreDeposit godoc
// @Summary Ignore An Unknown Transfer (SUPER_ADMIN)
// @Description For USDT the treasury received from a wallet that is no broker's, such as our own top-up.
// @Tags Settlements
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Deposit UUID"
// @Param request body dto.IgnoreDepositRequest true "Reason"
// @Success 200 {object} response.ResponseModel "Deposit ignored"
// @Failure 400 {object} response.ResponseModel "Invalid id or invalid_note"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "deposit_not_found"
// @Failure 409 {object} response.ResponseModel "deposit_state_conflict"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Router /deposits/{id}/ignore [post]
func (h *SettlementHandler) IgnoreDeposit(ctx echo.Context) error {
	id, adminID, handled, err := adminTarget(ctx)
	if handled {
		return err
	}
	var body dto.IgnoreDepositRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}
	if err := h.svc.IgnoreDeposit(ctx.Request().Context(), id, body.Reason, adminID); err != nil {
		return adminActionError(ctx, err, "failed to ignore deposit")
	}
	return response.Success(ctx, http.StatusOK, "deposit ignored", nil)
}

// RestoreDeposit godoc
// @Summary Restore An Ignored Transfer (SUPER_ADMIN)
// @Description No body, but Content-Type must be application/json.
// @Tags Settlements
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Deposit UUID"
// @Success 200 {object} response.ResponseModel "Deposit restored"
// @Failure 400 {object} response.ResponseModel "Invalid id"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 404 {object} response.ResponseModel "deposit_not_found"
// @Failure 409 {object} response.ResponseModel "deposit_state_conflict"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Router /deposits/{id}/restore [post]
func (h *SettlementHandler) RestoreDeposit(ctx echo.Context) error {
	id, adminID, handled, err := adminTarget(ctx)
	if handled {
		return err
	}
	if err := h.svc.RestoreDeposit(ctx.Request().Context(), id, adminID); err != nil {
		return adminActionError(ctx, err, "failed to restore deposit")
	}
	return response.Success(ctx, http.StatusOK, "deposit restored", nil)
}
