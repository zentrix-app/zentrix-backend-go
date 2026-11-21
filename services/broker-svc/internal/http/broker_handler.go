package http

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/parser"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/service"
)

type BrokerHandler struct {
	processor *service.Processor
	puller    *service.StatementPuller
	tenants   map[string]uuid.UUID
	logger    logger.Logger
}

func NewBrokerHandler(processor *service.Processor, puller *service.StatementPuller, tenants map[string]uuid.UUID, log logger.Logger) *BrokerHandler {
	return &BrokerHandler{processor: processor, puller: puller, tenants: tenants, logger: log}
}

// HealthCheck handles GET /health
// @Summary Broker Service Health
// @Description Health check and service readiness probe for the broker service
// @Tags System
// @Produce json
// @Success 200 {object} response.ResponseModel{data=entity.BrokerHealthResponse} "broker adapter service is healthy"
// @Router /health [get]
func (h *BrokerHandler) HealthCheck(c echo.Context) error {
	return response.Success(c, http.StatusOK, "broker adapter service is healthy", entity.BrokerHealthResponse{
		Service:   "broker-svc",
		Status:    "UP",
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	})
}

type BrokerSummaryDTO struct {
	BrokerID   string   `json:"brokerId"`
	Name       string   `json:"name"`
	Slug       string   `json:"slug"`
	WebhookURL *string  `json:"webhookUrl"`
	RefAPIURL  *string  `json:"refApiUrl"`
	IsActive   bool     `json:"isActive"`
	Wallets    []string `json:"wallets"`
}

// ListBrokers handles GET /api/v1/brokers
func (h *BrokerHandler) ListBrokers(c echo.Context) error {
	wh := "/api/v1/brokers/webhooks/exness"
	brokers := []BrokerSummaryDTO{
		{
			BrokerID:   "b0000000-0000-0000-0000-000000000001",
			Name:       "Exness",
			Slug:       "exness",
			WebhookURL: &wh,
			IsActive:   true,
			Wallets:    []string{},
		},
		{
			BrokerID:   "b0000000-0000-0000-0000-000000000002",
			Name:       "Binance",
			Slug:       "binance",
			IsActive:   true,
			Wallets:    []string{},
		},
		{
			BrokerID:   "b0000000-0000-0000-0000-000000000003",
			Name:       "Bybit",
			Slug:       "bybit",
			IsActive:   true,
			Wallets:    []string{},
		},
		{
			BrokerID:   "b0000000-0000-0000-0000-000000000004",
			Name:       "OKX",
			Slug:       "okx",
			IsActive:   true,
			Wallets:    []string{},
		},
	}
	return response.Success(c, http.StatusOK, "brokers retrieved", brokers)
}

// UploadCSVReport handles POST /api/v1/brokers/reports/csv
// @Summary Upload Broker CSV Report
// @Description Admin upload of a trade report. Required columns: account, ticket, symbol, lots, close_time (UTC), rebate; optional currency (default USD).
// @Tags Brokers
// @Accept mpfd
// @Produce json
// @Param tenant_id formData string true "Tenant UUID" default(00000000-0000-0000-0000-000000000001)
// @Param file formData file true "Broker Trade CSV File (.csv)"
// @Success 200 {object} response.ResponseModel{data=service.Result} "broker CSV report processed"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 503 {object} response.ResponseModel "Database or event bus unavailable, retry"
// @Security BearerAuth
// @Failure 401 {object} response.ResponseModel "Admin token required"
// @Router /brokers/reports/csv [post]
func (h *BrokerHandler) UploadCSVReport(ctx echo.Context) error {
	tenantID, err := uuid.Parse(ctx.FormValue("tenant_id"))
	if err != nil {
		return response.BadRequest(ctx, "tenant_id form field must be a tenant UUID")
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

	res, err := h.processor.IngestTrades(ctx.Request().Context(), tenantID, trades)
	if err != nil {
		return h.fail(ctx, err)
	}
	return response.Success(ctx, http.StatusOK, "broker CSV report processed", res)
}

// WebhookIngest handles POST /api/v1/brokers/webhooks/{broker}
// @Summary Broker Webhook (push)
// @Description Broker pushes CLIENT_UPSERT, ACCOUNT_UPSERT and TRADE_CLOSED events. The tenant comes from the verified signature. Clawbacks are only accepted on the daily statement.
// @Tags Brokers
// @Accept json
// @Produce json
// @Param broker path string true "Broker Identifier (e.g. exness, xm)" default(exness)
// @Param X-Zentrix-Timestamp header string true "Unix seconds; rejected when more than 5 minutes off"
// @Param X-Zentrix-Signature header string true "sha256=hex(HMAC-SHA256(broker secret, timestamp + \".\" + raw body))"
// @Param request body entity.WebhookEnvelope true "Webhook events"
// @Success 200 {object} response.ResponseModel{data=service.Result} "accepted / rejected per event"
// @Failure 400 {object} response.ResponseModel "Invalid envelope"
// @Failure 401 {object} response.ResponseModel "Invalid signature"
// @Failure 503 {object} response.ResponseModel "Database or event bus unavailable, retry"
// @Router /brokers/webhooks/{broker} [post]
func (h *BrokerHandler) WebhookIngest(ctx echo.Context) error {
	tenantID, ok := webhookTenant(ctx)
	if !ok {
		return response.Unauthorized(ctx, "webhook not authenticated")
	}

	var env entity.WebhookEnvelope
	if err := decodeBody(ctx.Request().Body, &env); err != nil {
		return response.BadRequest(ctx, "invalid JSON envelope: "+err.Error())
	}

	res, err := h.processor.ProcessWebhook(ctx.Request().Context(), tenantID, &env)
	if err != nil {
		return h.fail(ctx, err)
	}
	return response.Success(ctx, http.StatusOK, "webhook processed", res)
}

// UploadStatement handles POST /api/v1/brokers/{broker}/statements
// @Summary Upload Daily Statement (push)
// @Description Admin uploads a broker's daily statement. Lines are idempotent, so re-uploading a day is safe. Totals must match the lines or nothing is applied.
// @Tags Brokers
// @Accept json
// @Produce json
// @Param broker path string true "Broker Identifier" default(exness)
// @Param request body entity.Statement true "Daily statement"
// @Success 200 {object} response.ResponseModel{data=service.Result} "statement processed"
// @Failure 400 {object} response.ResponseModel "Invalid statement or totals mismatch"
// @Failure 404 {object} response.ResponseModel "Unknown broker"
// @Security BearerAuth
// @Router /brokers/{broker}/statements [post]
func (h *BrokerHandler) UploadStatement(ctx echo.Context) error {
	tenantID, ok := h.tenants[strings.ToLower(ctx.Param("broker"))]
	if !ok {
		return response.NotFound(ctx, "unknown broker")
	}

	var st entity.Statement
	if err := decodeBody(ctx.Request().Body, &st); err != nil {
		return response.BadRequest(ctx, "invalid JSON statement: "+err.Error())
	}

	res, err := h.processor.ProcessStatement(ctx.Request().Context(), tenantID, &st, entity.StatementSourceUpload)
	if err != nil {
		return h.fail(ctx, err)
	}
	return response.Success(ctx, http.StatusOK, "statement processed", res)
}

// PullStatement handles POST /api/v1/brokers/{broker}/statements/pull
// @Summary Pull Daily Statement Now (pull)
// @Description Admin triggers a pull of one day's statement from the broker's statement endpoint (normally done daily by the scheduler).
// @Tags Brokers
// @Produce json
// @Param broker path string true "Broker Identifier" default(exness)
// @Param date query string true "Statement date YYYY-MM-DD"
// @Success 200 {object} response.ResponseModel{data=service.Result} "statement pulled and processed"
// @Failure 400 {object} response.ResponseModel "Invalid date or statement"
// @Failure 404 {object} response.ResponseModel "No statement source for this broker"
// @Failure 503 {object} response.ResponseModel "Broker endpoint, database or event bus unavailable"
// @Security BearerAuth
// @Router /brokers/{broker}/statements/pull [post]
func (h *BrokerHandler) PullStatement(ctx echo.Context) error {
	res, err := h.puller.PullNow(ctx.Request().Context(), strings.ToLower(ctx.Param("broker")), ctx.QueryParam("date"))
	if err != nil {
		return h.fail(ctx, err)
	}
	return response.Success(ctx, http.StatusOK, "statement pulled and processed", res)
}

// ListPartners handles GET /api/v1/brokers/{broker}/partners
// @Summary List Broker Partners (F0 candidates)
// @Description Clients the broker reports as partner / IB, with their Zentrix membership if they have logged in. A hint for creating the tenant's F0; it never changes the tree.
// @Tags Brokers
// @Produce json
// @Param broker path string true "Broker Identifier" default(exness)
// @Success 200 {object} response.ResponseModel{data=[]entity.PartnerView} "partners"
// @Failure 404 {object} response.ResponseModel "Unknown broker"
// @Security BearerAuth
// @Router /brokers/{broker}/partners [get]
func (h *BrokerHandler) ListPartners(ctx echo.Context) error {
	tenantID, ok := h.tenants[strings.ToLower(ctx.Param("broker"))]
	if !ok {
		return response.NotFound(ctx, "unknown broker")
	}
	partners, err := h.processor.ListPartners(ctx.Request().Context(), tenantID)
	if err != nil {
		return h.fail(ctx, err)
	}
	return response.Success(ctx, http.StatusOK, "broker partners", partners)
}

func (h *BrokerHandler) fail(ctx echo.Context, err error) error {
	switch {
	case errors.Is(err, service.ErrInvalidEnvelope):
		return response.BadRequest(ctx, err.Error())
	case errors.Is(err, service.ErrUnknownSource):
		return response.NotFound(ctx, err.Error())
	default:
		if h.logger != nil {
			h.logger.Error("broker ingestion failed", logger.Error(err))
		}
		// Infrastructure failure: nothing is lost, the sender retries.
		return response.Error(ctx, http.StatusServiceUnavailable, "temporarily unavailable, retry later", nil)
	}
}

// decodeBody rejects unknown fields so a misspelled field is reported instead
// of silently arriving as an empty value.
func decodeBody(body io.Reader, v any) error {
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected data after JSON body")
	}
	return nil
}
