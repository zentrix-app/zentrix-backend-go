package http

import (
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/domain"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/parser"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/service"
)

type BrokerHandler struct {
	ingestionSvc service.IngestionService
	logger       logger.Logger
}

func NewBrokerHandler(svc service.IngestionService, log logger.Logger) *BrokerHandler {
	return &BrokerHandler{
		ingestionSvc: svc,
		logger:       log,
	}
}

// HealthCheck handles GET /health and /api/v1/brokers/health
// @Summary Broker Service Health
// @Description Health check and service readiness probe
// @Tags System
// @Produce json
// @Success 200 {object} response.ResponseModel "broker adapter service is healthy"
// @Router /health [get]
func (h *BrokerHandler) HealthCheck(c *fiber.Ctx) error {
	return response.Success(c, fiber.StatusOK, "broker adapter service is healthy", fiber.Map{
		"service":   "broker-svc",
		"status":    "UP",
		"timestamp": time.Now().UTC().Format(time.RFC3339),
	})
}

// UploadCSVReport handles POST /api/v1/brokers/reports/csv
// @Summary Upload Broker CSV Report
// @Description Upload CSV report from MT4/MT5 brokers (Exness, XM, etc.) to ingest trades and resolve IB accounts.
// @Tags Brokers
// @Accept mpfd
// @Produce json
// @Param tenant_id formData string true "Tenant UUID" default(00000000-0000-0000-0000-000000000001)
// @Param file formData file true "Broker Trade CSV File (.csv)"
// @Success 200 {object} response.ResponseModel{data=service.IngestionSummary} "broker CSV report processed successfully"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /brokers/reports/csv [post]
func (h *BrokerHandler) UploadCSVReport(ctx *fiber.Ctx) error {
	tenantIDStr := ctx.FormValue("tenant_id")
	if tenantIDStr == "" {
		return response.BadRequest(ctx, "tenant_id form field is required")
	}
	tenantID, err := uuid.Parse(tenantIDStr)
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_id")
	}

	fileHeader, err := ctx.FormFile("file")
	if err != nil {
		return response.BadRequest(ctx, "CSV file is required in 'file' form-data")
	}

	file, err := fileHeader.Open()
	if err != nil {
		return response.InternalError(ctx, "failed to open uploaded file", err)
	}
	defer file.Close()

	trades, err := parser.ParseBrokerCSV(file)
	if err != nil {
		return response.BadRequest(ctx, "CSV parsing failed: "+err.Error())
	}

	summary, err := h.ingestionSvc.IngestTrades(ctx.UserContext(), tenantID, trades)
	if err != nil {
		return response.InternalError(ctx, "trade ingestion failed", err)
	}

	return response.Success(ctx, fiber.StatusOK, "broker CSV report processed successfully", summary)
}

type WebhookTradeItem struct {
	AccountNumber  string  `json:"account_number" example:"1002345"`
	TicketID       string  `json:"ticket_id" example:"98765432"`
	Symbol         string  `json:"symbol" example:"EURUSD"`
	Lots           float64 `json:"lots" example:"1.50"`
	CloseTime      string  `json:"close_time" example:"2026-10-25T14:30:00Z"`
	RebateAmount   string  `json:"rebate_amount" example:"15.00"`
	RebateCurrency string  `json:"rebate_currency" example:"USD"`
}

type WebhookPayload struct {
	TenantID string             `json:"tenant_id" example:"00000000-0000-0000-0000-000000000001"`
	Trades   []WebhookTradeItem `json:"trades"`
}

// WebhookIngest handles POST /api/v1/brokers/webhooks/{broker}
// @Summary Ingest Broker Webhook Trades
// @Description Webhook endpoint for direct broker trade notifications (JSON format).
// @Tags Brokers
// @Accept json
// @Produce json
// @Param broker path string true "Broker Identifier (e.g. exness, xm)" default(exness)
// @Param request body WebhookPayload true "Broker Trades Payload"
// @Success 200 {object} response.ResponseModel{data=service.IngestionSummary} "broker webhook trades ingested"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 500 {object} response.ResponseModel "Internal server error"
// @Router /brokers/webhooks/{broker} [post]
func (h *BrokerHandler) WebhookIngest(ctx *fiber.Ctx) error {
	var payload WebhookPayload
	if err := ctx.BodyParser(&payload); err != nil {
		return response.BadRequest(ctx, "invalid JSON payload")
	}

	tenantID, err := uuid.Parse(payload.TenantID)
	if err != nil {
		return response.BadRequest(ctx, "invalid tenant_id")
	}

	var rawTrades []domain.RawBrokerTrade
	for _, t := range payload.Trades {
		lots := decimal.NewFromFloat(t.Lots)
		rebate, err := decimal.NewFromString(t.RebateAmount)
		if err != nil {
			continue
		}
		closeTime, err := time.Parse(time.RFC3339, t.CloseTime)
		if err != nil {
			closeTime = time.Now().UTC()
		}
		curr := t.RebateCurrency
		if curr == "" {
			curr = "USD"
		}

		rawTrades = append(rawTrades, domain.RawBrokerTrade{
			AccountNumber:  t.AccountNumber,
			TicketID:       t.TicketID,
			Symbol:         t.Symbol,
			Lots:           lots,
			CloseTime:      closeTime,
			RebateAmount:   rebate,
			RebateCurrency: curr,
		})
	}

	summary, err := h.ingestionSvc.IngestTrades(ctx.UserContext(), tenantID, rawTrades)
	if err != nil {
		return response.InternalError(ctx, "webhook ingestion failed", err)
	}

	return response.Success(ctx, fiber.StatusOK, "broker webhook trades ingested", summary)
}
