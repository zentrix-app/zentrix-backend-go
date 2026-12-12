package http

import (
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

type TradeHandler struct {
	logger       logger.Logger
	affiliateSvc service.AffiliateService
}

func NewTradeHandler(log logger.Logger, affiliateSvc service.AffiliateService) *TradeHandler {
	return &TradeHandler{
		logger:       log,
		affiliateSvc: affiliateSvc,
	}
}

// IngestTrade godoc
// @Summary Ingest Trade Settlement (Admin / Broker)
// @Description Ingests a closed trade to calculate and distribute multi-tier affiliate rebates.
// @Tags Trades
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.IngestTradeRequest true "Trade Ingestion Payload"
// @Success 200 {object} response.ResponseModel "Trade processed"
// @Failure 400 {object} response.ResponseModel "Bad request"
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
	// tenant_user_id may be empty: an account without a Zentrix member, the F0 keeps 100%.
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

	tx, comms, err := h.affiliateSvc.ProcessTrade(ctx.Request().Context(), service.IngestTradeCommand{
		TenantID:              tID,
		TenantUserID:          tuID,
		TradingAccountID:      taID,
		ExternalTransactionID: body.ExternalTransactionID,
		Symbol:                body.Symbol,
		Lots:                  body.Lots,
		CloseTime:             closeTime,
		RebateAmount:          rebate,
		RebateCurrency:        body.RebateCurrency,
	})
	if err != nil {
		return response.Error(ctx, http.StatusBadRequest, err.Error(), err)
	}

	return response.Success(ctx, http.StatusOK, "trade processed", echo.Map{
		"transaction": tx,
		"commissions": comms,
	})
}

// IngestClawback godoc
// @Summary Clawback Trade Commission (Admin / Broker)
// @Description Recalls commission previously distributed for an aborted/cancelled trade.
// @Tags Trades
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body dto.ClawbackTradeRequest true "Clawback Payload"
// @Success 200 {object} response.ResponseModel "Clawback processed"
// @Failure 400 {object} response.ResponseModel "Bad request"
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
	var closeTime time.Time
	if body.CloseTime != "" {
		parsedTime, err := time.Parse(time.RFC3339, body.CloseTime)
		if err != nil {
			return response.BadRequest(ctx, "invalid close_time format (RFC3339 required)")
		}
		closeTime = parsedTime
	}
	recall, err := decimal.NewFromString(body.RecallAmount)
	if err != nil {
		return response.BadRequest(ctx, "invalid recall_amount")
	}

	tx, comms, err := h.affiliateSvc.ProcessClawback(ctx.Request().Context(), service.IngestClawbackCommand{
		TenantID:                      tID,
		ExternalTransactionID:         body.ExternalTransactionID,
		OriginalExternalTransactionID: body.OriginalExternalTransactionID,
		CloseTime:                     closeTime,
		RecallAmount:                  recall,
		Currency:                      body.Currency,
	})
	if err != nil {
		return response.Error(ctx, http.StatusBadRequest, err.Error(), err)
	}

	return response.Success(ctx, http.StatusOK, "clawback processed", echo.Map{
		"transaction": tx,
		"commissions": comms,
	})
}
