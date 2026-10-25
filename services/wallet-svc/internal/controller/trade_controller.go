package controller

import (
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

type TradeController struct {
	logger       logger.Logger
	affiliateSvc service.AffiliateService
}

func NewTradeController(log logger.Logger, affiliateSvc service.AffiliateService) *TradeController {
	return &TradeController{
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
func (c *TradeController) IngestTrade(ctx *fiber.Ctx) error {
	var body dto.IngestTradeRequest
	if err := ctx.BodyParser(&body); err != nil {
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
	taID, _ := uuid.Parse(body.TradingAccountID)
	closeTime, err := time.Parse(time.RFC3339, body.CloseTime)
	if err != nil {
		return response.BadRequest(ctx, "invalid close_time format (RFC3339 required)")
	}
	rebate, err := decimal.NewFromString(body.RebateAmount)
	if err != nil {
		return response.BadRequest(ctx, "invalid rebate_amount")
	}

	tx, comms, err := c.affiliateSvc.ProcessTrade(ctx.UserContext(), service.IngestTradeCommand{
		TenantID:              tID,
		TenantUserID:          tuID,
		TradingAccountID:      taID,
		ExternalTransactionID: body.ExternalTransactionID,
		Symbol:                body.Symbol,
		Lots:                  decimal.NewFromFloat(body.Lots),
		CloseTime:             closeTime,
		RebateAmount:          rebate,
		RebateCurrency:        body.RebateCurrency,
	})
	if err != nil {
		return response.Error(ctx, fiber.StatusBadRequest, err.Error(), err)
	}

	return response.Success(ctx, fiber.StatusOK, "trade processed", fiber.Map{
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
func (c *TradeController) IngestClawback(ctx *fiber.Ctx) error {
	var body dto.ClawbackTradeRequest
	if err := ctx.BodyParser(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	tID, err := uuid.Parse(body.TenantID)
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_id")
	}
	closeTime, _ := time.Parse(time.RFC3339, body.CloseTime)
	recall, err := decimal.NewFromString(body.RecallAmount)
	if err != nil {
		return response.BadRequest(ctx, "invalid recall_amount")
	}

	tx, comms, err := c.affiliateSvc.ProcessClawback(ctx.UserContext(), service.IngestClawbackCommand{
		TenantID:                      tID,
		ExternalTransactionID:         body.ExternalTransactionID,
		OriginalExternalTransactionID: body.OriginalExternalTransactionID,
		CloseTime:                     closeTime,
		RecallAmount:                  recall,
		Currency:                      body.Currency,
	})
	if err != nil {
		return response.Error(ctx, fiber.StatusBadRequest, err.Error(), err)
	}

	return response.Success(ctx, fiber.StatusOK, "clawback processed", fiber.Map{
		"transaction": tx,
		"commissions": comms,
	})
}
