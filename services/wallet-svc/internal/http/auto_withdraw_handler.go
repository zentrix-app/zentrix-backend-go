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
	Threshold    json.RawMessage `json:"threshold"`
	UserWalletID *string         `json:"user_wallet_id"`
}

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
