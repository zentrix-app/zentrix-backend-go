package controller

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

type BrokerController struct {
	ingestionSvc service.IngestionService
	logger       logger.Logger
}

func NewBrokerController(svc service.IngestionService, log logger.Logger) *BrokerController {
	return &BrokerController{
		ingestionSvc: svc,
		logger:       log,
	}
}

// UploadCSVReport handles POST /api/v1/brokers/reports/csv
func (c *BrokerController) UploadCSVReport(ctx *fiber.Ctx) error {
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

	summary, err := c.ingestionSvc.IngestTrades(ctx.UserContext(), tenantID, trades)
	if err != nil {
		return response.InternalError(ctx, "trade ingestion failed", err)
	}

	return response.Success(ctx, fiber.StatusOK, "broker CSV report processed successfully", summary)
}

type WebhookPayload struct {
	TenantID string `json:"tenant_id"`
	Trades   []struct {
		AccountNumber  string  `json:"account_number"`
		TicketID       string  `json:"ticket_id"`
		Symbol         string  `json:"symbol"`
		Lots           float64 `json:"lots"`
		CloseTime      string  `json:"close_time"`
		RebateAmount   string  `json:"rebate_amount"`
		RebateCurrency string  `json:"rebate_currency"`
	} `json:"trades"`
}

// WebhookIngest handles POST /api/v1/brokers/webhooks/:broker
func (c *BrokerController) WebhookIngest(ctx *fiber.Ctx) error {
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

	summary, err := c.ingestionSvc.IngestTrades(ctx.UserContext(), tenantID, rawTrades)
	if err != nil {
		return response.InternalError(ctx, "webhook ingestion failed", err)
	}

	return response.Success(ctx, fiber.StatusOK, "broker webhook trades ingested", summary)
}
