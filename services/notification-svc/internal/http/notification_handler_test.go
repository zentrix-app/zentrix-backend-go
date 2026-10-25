package http

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
)

func setupTestApp() (*fiber.App, service.NotificationService) {
	app := fiber.New()
	log := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{Level: "info", Stdout: false}))
	mockSender := service.NewMockEmailSender(log)
	notifSvc := service.NewNotificationService(mockSender, log)

	SetupRoutes(app, notifSvc, "mock", log)
	return app, notifSvc
}

func TestHealthCheck(t *testing.T) {
	app, _ := setupTestApp()

	req := httptest.NewRequest("GET", "/health", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != fiber.StatusOK {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}

	body, _ := io.ReadAll(resp.Body)
	var res map[string]interface{}
	_ = json.Unmarshal(body, &res)

	data := res["data"].(map[string]interface{})
	if data["service"] != "notification-svc" || data["status"] != "UP" {
		t.Errorf("unexpected health data: %v", data)
	}
}

func TestSendTestEmail(t *testing.T) {
	app, _ := setupTestApp()

	payload := map[string]interface{}{
		"recipient": "test@example.com",
		"template":  "WALLET_OTP",
		"data": map[string]interface{}{
			"otp_code":        "654321",
			"expired_minutes": 15,
		},
	}
	body, _ := json.Marshal(payload)

	req := httptest.NewRequest("POST", "/api/v1/notifications/test-send", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != fiber.StatusOK {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}
}

func TestPreviewTemplate(t *testing.T) {
	app, _ := setupTestApp()

	payload := map[string]interface{}{
		"template": "PAYOUT_RECEIPT",
		"data": map[string]interface{}{
			"receive_amount": "150.000000",
			"amount":         "150.200000",
			"fee":            "0.200000",
			"wallet_address": "0x1234567890123456789012345678901234567890",
			"tx_hash":        "0xabcdef1234567890",
		},
	}
	body, _ := json.Marshal(payload)

	req := httptest.NewRequest("POST", "/api/v1/notifications/preview", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != fiber.StatusOK {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}
}

func TestSwaggerEndpoint(t *testing.T) {
	app, _ := setupTestApp()

	req := httptest.NewRequest("GET", "/swagger/index.html", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != fiber.StatusOK {
		t.Errorf("expected 200 OK for swagger UI, got %d", resp.StatusCode)
	}
}
