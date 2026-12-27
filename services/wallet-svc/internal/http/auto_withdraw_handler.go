package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

type AutoWithdrawHandler struct {
	logger logger.Logger
	svc    service.AutoWithdrawService
}

func NewAutoWithdrawHandler(log logger.Logger, svc service.AutoWithdrawService) *AutoWithdrawHandler {
	return &AutoWithdrawHandler{logger: log, svc: svc}
}

type updateAutoWithdrawRequest struct {
	TenantID     string          `json:"tenant_id"`
	TenantUserID string          `json:"tenant_user_id"`
	Enabled      bool            `json:"enabled"`
	Threshold    json.RawMessage `json:"threshold" swaggertype:"string" example:"100.000000"`
	UserWalletID *string         `json:"user_wallet_id"`
}

// GetConfig godoc
// @Summary Get Auto-Withdraw Setting
// @Description A member who never saved one gets the default: off, threshold 100 USDT. available is false while the platform has the feature switched off; last_attempt_at and last_error describe the worker's latest attempt.
// @Tags Auto Withdraw
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param tenantUserId path string true "Tenant User UUID"
// @Success 200 {object} response.ResponseModel{data=entity.AutoWithdrawConfig} "Auto-withdraw config retrieved"
// @Failure 400 {object} response.ResponseModel "Invalid UUID"
// @Failure 403 {object} response.ResponseModel "Another member's account, or a tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "Tenant user not found"
// @Router /auto-withdraw/{tenantId}/{tenantUserId} [get]
func (h *AutoWithdrawHandler) GetConfig(ctx echo.Context) error {
	tID, err := uuid.Parse(ctx.Param("tenantId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenantId")
	}
	tuID, err := uuid.Parse(ctx.Param("tenantUserId"))
	if err != nil {
		return response.BadRequest(ctx, "invalid tenantUserId")
	}

	cfg, err := h.svc.GetConfig(ctx.Request().Context(), tID, tuID)
	if err != nil {
		return response.InternalError(ctx, "get auto-withdraw config failed", err)
	}
	return response.Success(ctx, http.StatusOK, "auto-withdraw config retrieved", cfg)
}

// UpdateConfig godoc
// @Summary Save Auto-Withdraw Setting (member or SUPER_ADMIN)
// @Description Replaces the whole setting. threshold is at least 10 USDT and, when enabled, at most the current max_amount. Without user_wallet_id, enabling uses the default payout wallet. Saving also lets a failed attempt run again the same day.
// @Tags Auto Withdraw
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body updateAutoWithdrawRequest true "Auto-withdraw setting"
// @Success 200 {object} response.ResponseModel{data=entity.AutoWithdrawConfig} "Auto-withdraw config updated"
// @Failure 400 {object} response.ResponseModel "Invalid field or threshold, or the payout wallet is not verified"
// @Failure 403 {object} response.ResponseModel "Another member's account, or an operator"
// @Failure 404 {object} response.ResponseModel "Tenant user not found"
// @Router /auto-withdraw [put]
func (h *AutoWithdrawHandler) UpdateConfig(ctx echo.Context) error {
	var body updateAutoWithdrawRequest
	if err := ctx.Bind(&body); err != nil {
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
	if denied, err := denyForeignBody(ctx, tID, tuID); denied {
		return err
	}

	threshold, err := parseDecimalField(body.Threshold)
	if err != nil {
		return response.BadRequest(ctx, "invalid threshold")
	}

	var walletID *uuid.UUID
	if body.UserWalletID != nil && strings.TrimSpace(*body.UserWalletID) != "" {
		id, err := uuid.Parse(strings.TrimSpace(*body.UserWalletID))
		if err != nil {
			return response.BadRequest(ctx, "invalid user_wallet_id")
		}
		walletID = &id
	}

	cmd := service.UpdateAutoWithdrawCommand{
		TenantID:     tID,
		TenantUserID: tuID,
		Enabled:      body.Enabled,
		Threshold:    threshold,
		UserWalletID: walletID,
		AdminID:      actingAdmin(ctx),
	}
	var cfg *entity.AutoWithdrawConfig
	err = withAudit(ctx, func(txCtx context.Context) (adminaccess.Entry, error) {
		var err error
		if cfg, err = h.svc.UpdateConfig(txCtx, cmd); err != nil {
			return adminaccess.Entry{}, err
		}
		return adminaccess.Entry{
			Action:     "auto_withdraw.update",
			Category:   adminaccess.CategoryWallet,
			TenantID:   &tID,
			TargetType: "auto_withdraw_config",
			TargetID:   tuID.String(),
			NewValue:   map[string]any{"enabled": cfg.Enabled, "threshold": cfg.Threshold, "user_wallet_id": cfg.UserWalletID},
		}, nil
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrInvalidAutoWithdrawThreshold),
			errors.Is(err, service.ErrWithdrawalPrecision),
			errors.Is(err, service.ErrWithdrawalAboveMax),
			errors.Is(err, service.ErrPayoutWalletNotActive):
			return response.BadRequest(ctx, err.Error())
		default:
			return response.InternalError(ctx, "update auto-withdraw config failed", err)
		}
	}
	return response.Success(ctx, http.StatusOK, "auto-withdraw config updated", cfg)
}

func parseDecimalField(raw json.RawMessage) (decimal.Decimal, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return decimal.Zero, errors.New("empty decimal")
	}
	trimmed = strings.Trim(trimmed, `"`)
	return decimal.NewFromString(trimmed)
}
