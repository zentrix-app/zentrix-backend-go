package http

import (
	"context"
	"net/http"
	"time"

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

type TradeHandler struct {
	logger       logger.Logger
	affiliateSvc service.AffiliateService
	recalls      *service.IngestFailureService
}

// WithRecalls applies clawbacks that arrived before the trade an admin ingests.
func (h *TradeHandler) WithRecalls(failures *service.IngestFailureService) *TradeHandler {
	h.recalls = failures
	return h
}

func NewTradeHandler(log logger.Logger, affiliateSvc service.AffiliateService) *TradeHandler {
	return &TradeHandler{
		logger:       log,
		affiliateSvc: affiliateSvc,
	}
}

// IngestTrade godoc
// @Summary Ingest Trade Settlement (SUPER_ADMIN)
// @Description Ingests a closed trade to calculate and distribute multi-tier affiliate rebates. The commission stays in the held balance until the broker pays the settlement. Leave tenant_user_id empty for an account without a member: the F0 then keeps 100%. Sending the same trade again returns it without paying twice.
// @Tags Trades
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.IngestTradeRequest true "Trade Ingestion Payload"
// @Success 200 {object} response.ResponseModel{data=object{transaction=entity.Transaction,commissions=[]entity.CommissionTransaction}} "Trade processed"
// @Failure 400 {object} response.ResponseModel "Invalid field or currency, an account of another tenant or member, or the tenant has no F0"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 409 {object} response.ResponseModel "The id already belongs to a different transaction"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Router /trades/ingest [post]
func (h *TradeHandler) IngestTrade(ctx echo.Context) error {
	var body dto.IngestTradeRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	tID, err := uuid.Parse(body.TenantID)
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_id")
	}
	if denied, err := denyOutOfScope(ctx, tID); denied {
		return err
	}
	// tenant_user_id may be empty: an account without a Zentrix member, whose trades wait until he has a place in the tree.
	var tuID *uuid.UUID
	if body.TenantUserID != "" {
		id, err := uuid.Parse(body.TenantUserID)
		if err != nil {
			return response.BadRequest(ctx, "invalid tenant_user_id")
		}
		tuID = &id
	}
	taID, err := uuid.Parse(body.TradingAccountID)
	if err != nil {
		return response.BadRequest(ctx, "invalid trading_account_id")
	}
	closeTime, err := time.Parse(time.RFC3339, body.CloseTime)
	if err != nil {
		return response.BadRequest(ctx, "invalid close_time format (RFC3339 required)")
	}
	rebate, err := decimal.NewFromString(body.RebateAmount)
	if err != nil {
		return response.BadRequest(ctx, "invalid rebate_amount")
	}

	cmd := service.IngestTradeCommand{
		TenantID:              tID,
		TenantUserID:          tuID,
		TradingAccountID:      taID,
		ExternalTransactionID: body.ExternalTransactionID,
		Symbol:                body.Symbol,
		Lots:                  body.Lots,
		CloseTime:             closeTime,
		RebateAmount:          rebate,
		RebateCurrency:        body.RebateCurrency,
	}
	var tx *entity.Transaction
	var comms []*entity.CommissionTransaction
	err = withAudit(ctx, func(txCtx context.Context) (adminaccess.Entry, error) {
		var err error
		if tx, comms, err = h.affiliateSvc.ProcessTrade(txCtx, cmd); err != nil {
			return adminaccess.Entry{}, err
		}
		return tradeAudit("trade.ingest", tx), nil
	})
	if err != nil {
		return requestError(ctx, http.StatusBadRequest, err)
	}
	if h.recalls != nil {
		applyRecalls(ctx, h.logger, h.recalls, tx.TenantID, tx.ExternalTransactionID)
	}

	return response.Success(ctx, http.StatusOK, "trade processed", echo.Map{
		"transaction": tx,
		"commissions": comms,
	})
}

// IngestClawback godoc
// @Summary Clawback Trade Commission (SUPER_ADMIN)
// @Description Recalls commission previously distributed for an aborted/cancelled trade, at the rates of that trade. It is taken from the held balance, or from the available balance (which may go negative) once the commission was released. close_time is optional and not stored. Sending the same recall again returns it without deducting twice.
// @Tags Trades
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.ClawbackTradeRequest true "Clawback Payload"
// @Success 200 {object} response.ResponseModel{data=object{transaction=entity.Transaction,commissions=[]entity.CommissionTransaction}} "Clawback processed"
// @Failure 400 {object} response.ResponseModel "Invalid field, original trade not received, another currency, or more than is left on the trade"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Failure 409 {object} response.ResponseModel "The id already belongs to a different transaction"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Router /trades/clawback [post]
func (h *TradeHandler) IngestClawback(ctx echo.Context) error {
	var body dto.ClawbackTradeRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	tID, err := uuid.Parse(body.TenantID)
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_id")
	}
	if denied, err := denyOutOfScope(ctx, tID); denied {
		return err
	}
	// Checked but not used: a recall takes the close time of its trade.
	if body.CloseTime != "" {
		if _, err := time.Parse(time.RFC3339, body.CloseTime); err != nil {
			return response.BadRequest(ctx, "invalid close_time format (RFC3339 required)")
		}
	}
	recall, err := decimal.NewFromString(body.RecallAmount)
	if err != nil {
		return response.BadRequest(ctx, "invalid recall_amount")
	}

	cmd := service.IngestClawbackCommand{
		TenantID:                      tID,
		ExternalTransactionID:         body.ExternalTransactionID,
		OriginalExternalTransactionID: body.OriginalExternalTransactionID,
		RecallAmount:                  recall,
		Currency:                      body.Currency,
		Reason:                        body.Reason,
	}
	var tx *entity.Transaction
	var comms []*entity.CommissionTransaction
	err = withAudit(ctx, func(txCtx context.Context) (adminaccess.Entry, error) {
		var err error
		if tx, comms, err = h.affiliateSvc.ProcessClawback(txCtx, cmd); err != nil {
			return adminaccess.Entry{}, err
		}
		return tradeAudit("trade.clawback", tx), nil
	})
	if err != nil {
		return requestError(ctx, http.StatusBadRequest, err)
	}

	return response.Success(ctx, http.StatusOK, "clawback processed", echo.Map{
		"transaction": tx,
		"commissions": comms,
	})
}

// applyRecalls runs after the trade committed: on an error the recalls stay OPEN for an admin, and the trade stands.
func applyRecalls(ctx echo.Context, log logger.Logger, failures *service.IngestFailureService, tenantID uuid.UUID, ticket string) {
	if err := failures.ApplyRecalls(ctx.Request().Context(), tenantID, ticket); err != nil && log != nil {
		log.WithContext(ctx.Request().Context()).Error("recorded recalls not applied", logger.Error(err), logger.String("ticket", ticket))
	}
}

func tradeAudit(action string, tx *entity.Transaction) adminaccess.Entry {
	return adminaccess.Entry{
		Action:     action,
		Category:   adminaccess.CategoryStatement,
		TenantID:   &tx.TenantID,
		TargetType: "transaction",
		TargetID:   tx.ID.String(),
		NewValue: map[string]any{
			"external_transaction_id": tx.ExternalTransactionID, "original_transaction_id": tx.OriginalTransactionID,
			"rebate_usd": tx.RebateUsd, "tenant_user_id": tx.TenantUserID, "clawback_reason": tx.ClawbackReason,
		},
	}
}
