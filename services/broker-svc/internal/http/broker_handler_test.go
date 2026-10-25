package http

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/domain"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/service"
)

type mockIngestionService struct{}

func (m *mockIngestionService) IngestTrades(ctx context.Context, tenantID uuid.UUID, trades []domain.RawBrokerTrade) (*service.IngestionSummary, error) {
	return &service.IngestionSummary{
		TotalProcessed: len(trades),
		TotalPublished: len(trades),
		TotalSkipped:   0,
	}, nil
}

func setupTestApp() *fiber.App {
	app := fiber.New()
	log := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{Level: "info", Stdout: false}))
	mockSvc := &mockIngestionService{}
	handler := NewBrokerHandler(mockSvc, log)

	SetupRoutes(app, handler, log)
	return app
}

func TestHealthCheck(t *testing.T) {
	app := setupTestApp()

	req := httptest.NewRequest("GET", "/health", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != fiber.StatusOK {
		t.Errorf("expected 200 OK, got %d", resp.StatusCode)
	}
}

func TestSwaggerEndpoint(t *testing.T) {
	app := setupTestApp()

	req := httptest.NewRequest("GET", "/swagger/index.html", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != fiber.StatusOK {
		t.Errorf("expected 200 OK for swagger UI, got %d", resp.StatusCode)
	}
}

func TestWebhookIngest(t *testing.T) {
	app := setupTestApp()

	payload := WebhookPayload{
		TenantID: uuid.New().String(),
		Trades: []WebhookTradeItem{
			{
				AccountNumber:  "123456",
				TicketID:       "998877",
				Symbol:         "EURUSD",
				Lots:           1.5,
				CloseTime:      "2026-10-25T12:00:00Z",
				RebateAmount:   "15.00",
				RebateCurrency: "USD",
			},
		},
	}
	body, _ := json.Marshal(payload)

	req := httptest.NewRequest("POST", "/api/v1/brokers/webhooks/exness", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != fiber.StatusOK {
		t.Errorf("expected 200 OK, got %d", resp.StatusCode)
	}
}
