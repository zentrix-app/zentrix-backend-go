package http

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
)

var testKeys *jwttest.Pair

func setupTestApp(t *testing.T) (*echo.Echo, service.NotificationService) {
	e := echo.New()
	testKeys = jwttest.NewPair(t)
	log := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{Level: "info", Stdout: false}))
	mockSender := service.NewMockEmailSender(log)
	notifSvc := service.NewNotificationService(mockSender, log)

	SetupRoutes(e, notifSvc, "mock", log, testKeys.Verifier)
	return e, notifSvc
}

func testRequest(e *echo.Echo, req *http.Request) *http.Response {
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec.Result()
}

func TestHealthCheck(t *testing.T) {
	e, _ := setupTestApp(t)

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	resp := testRequest(e, req)

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}

	body, _ := io.ReadAll(resp.Body)
	var res map[string]any
	_ = json.Unmarshal(body, &res)

	data := res["data"].(map[string]any)
	if data["service"] != "notification-svc" || data["status"] != "UP" {
		t.Errorf("unexpected health data: %v", data)
	}
}

func TestSendTestEmail(t *testing.T) {
	e, _ := setupTestApp(t)

	payload := map[string]any{
		"recipient": "test@example.com",
		"template":  "WALLET_OTP",
		"data": map[string]any{
			"otp_code":        "654321",
			"expired_minutes": 15,
		},
	}
	body, _ := json.Marshal(payload)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/test-send", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testKeys.AdminToken(t))
	req.Header.Set("Content-Type", "application/json")

	resp := testRequest(e, req)

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}
}

func TestPreviewTemplate(t *testing.T) {
	e, _ := setupTestApp(t)

	payload := map[string]any{
		"template": "PAYOUT_RECEIPT",
		"data": map[string]any{
			"receive_amount": "150.000000",
			"amount":         "150.200000",
			"fee":            "0.200000",
			"wallet_address": "0x1234567890123456789012345678901234567890",
			"tx_hash":        "0xabcdef1234567890",
		},
	}
	body, _ := json.Marshal(payload)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/preview", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testKeys.AdminToken(t))
	req.Header.Set("Content-Type", "application/json")

	resp := testRequest(e, req)

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}
}

func TestSwaggerEndpoint(t *testing.T) {
	e, _ := setupTestApp(t)

	req := httptest.NewRequest(http.MethodGet, "/swagger/index.html", nil)
	resp := testRequest(e, req)

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK for swagger UI, got %d", resp.StatusCode)
	}
}

func TestNotificationRoutesRequireAdmin(t *testing.T) {
	e, _ := setupTestApp(t)
	for _, path := range []string{"/api/v1/notifications/test-send", "/api/v1/notifications/preview"} {
		for name, token := range map[string]string{"no token": "", "user token": testKeys.UserToken(t)} {
			req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader([]byte(`{"to":"victim@example.com"}`)))
			req.Header.Set("Content-Type", "application/json")
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			resp := testRequest(e, req)
			if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
				t.Errorf("%s with %s: status %d", path, name, resp.StatusCode)
			}
		}
	}
}
