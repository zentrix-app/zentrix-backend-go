package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/sender"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
)

var testKeys *jwttest.Pair

func setupTestApp(t *testing.T) (*echo.Echo, service.NotificationService, *sender.MockEmailSender, *sender.MockTelegramSender) {
	e := echo.New()
	testKeys = jwttest.NewPair(t)
	log := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{Level: "info", Stdout: false}))
	mockEmail := sender.NewMockEmailSender(log)
	mockTelegram := sender.NewMockTelegramSender(log)
	notifSvc := service.NewNotificationService(mockEmail, mockTelegram, nil, "123456789", log)

	SetupRoutes(e, notifSvc, "mock", log, testKeys.Verifier, accessAs(&adminaccess.Access{Role: adminaccess.RoleSuperAdmin}))
	return e, notifSvc, mockEmail, mockTelegram
}

// accessAs replaces adminaccess.Middleware with a fixed live access for admin callers.
func accessAs(a *adminaccess.Access) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if caller, _ := c.Get(middleware.LocalsCaller).(*security.CallerClaims); caller != nil && caller.IsAdmin {
				adminaccess.Set(c, a)
			}
			return next(c)
		}
	}
}

func TestListNotifications_OperatorIsLimitedToItsTenants(t *testing.T) {
	_, svc, _, _ := setupTestApp(t)
	svc.SetRepository(&spyInboxRepo{})
	own := uuid.New()
	e := echo.New()
	SetupRoutes(e, svc, "mock", logger.NewNopLogger(), testKeys.Verifier, accessAs(&adminaccess.Access{Role: "OPERATOR", TenantIDs: []uuid.UUID{own}}))
	for tenant, want := range map[uuid.UUID]int{own: http.StatusOK, uuid.New(): http.StatusForbidden} {
		path := "/api/v1/notifications?tenantId=" + tenant.String() + "&tenantUserId=" + uuid.NewString()
		if code := doInbox(e, http.MethodGet, path, testKeys.AdminToken(t)); code != want {
			t.Errorf("tenant %s: got %d, want %d", tenant, code, want)
		}
	}
}

func testRequest(e *echo.Echo, req *http.Request) *http.Response {
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec.Result()
}

func TestHealthCheck(t *testing.T) {
	e, _, _, _ := setupTestApp(t)

	for _, path := range []string{"/health"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		resp := testRequest(e, req)

		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s: expected 200, got %d", path, resp.StatusCode)
		}

		body, _ := io.ReadAll(resp.Body)
		var res map[string]any
		_ = json.Unmarshal(body, &res)

		data, ok := res["data"].(map[string]any)
		if !ok || data["service"] != "notification-svc" || data["status"] != "UP" {
			t.Errorf("%s: unexpected health data: %v", path, data)
		}
	}
}

func TestSendTestNotification_Success(t *testing.T) {
	e, _, mockEmail, _ := setupTestApp(t)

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
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	if len(mockEmail.GetSentMails()) != 1 {
		t.Errorf("expected 1 email sent, got %d", len(mockEmail.GetSentMails()))
	}
	sent := mockEmail.GetSentMails()
	if len(sent) == 0 || sent[0].To != "test@example.com" {
		t.Errorf("unexpected email recipient: %v", sent)
	}
}

func TestSendTestNotification_EmailDefaultTemplate(t *testing.T) {
	e, _, mockEmail, _ := setupTestApp(t)

	// Omit channel and template: defaults to EMAIL and WALLET_OTP
	payload := map[string]any{
		"recipient": "default@example.com",
	}
	body, _ := json.Marshal(payload)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/test-send", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testKeys.AdminToken(t))
	req.Header.Set("Content-Type", "application/json")

	resp := testRequest(e, req)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	sent := mockEmail.GetSentMails()
	if len(sent) != 1 {
		t.Errorf("expected 1 email sent, got %d", len(sent))
	}
	if len(sent) > 0 && !strings.Contains(sent[0].TextBody, "888999") {
		t.Errorf("expected default OTP code 888999, got: %s", sent[0].TextBody)
	}
}

func TestSendTestNotification_Telegram(t *testing.T) {
	e, _, _, mockTelegram := setupTestApp(t)

	payload := map[string]any{
		"channel":   "TELEGRAM",
		"recipient": "987654321",
		"template":  "ADMIN_ALERT",
		"data": map[string]any{
			"severity": "CRITICAL",
			"reason":   "Simulated node crash for admin alert test",
		},
	}
	body, _ := json.Marshal(payload)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/test-send", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testKeys.AdminToken(t))
	req.Header.Set("Content-Type", "application/json")

	resp := testRequest(e, req)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	if mockTelegram.Count() != 1 {
		t.Errorf("expected 1 telegram sent, got %d", mockTelegram.Count())
	}
	last, ok := mockTelegram.LastMessage()
	if !ok || last.ChatID != "987654321" {
		t.Errorf("unexpected chat ID: %v", last)
	}
	if !strings.Contains(last.Text, "CRITICAL") || !strings.Contains(last.Text, "Simulated node crash") {
		t.Errorf("unexpected telegram message text: %s", last.Text)
	}
}

func TestSendTestNotification_TelegramDefaultChatID(t *testing.T) {
	e, _, _, mockTelegram := setupTestApp(t)

	// Omit recipient: falls back to adminChatID (123456789)
	payload := map[string]any{
		"channel":  "TELEGRAM",
		"template": "ADMIN_ALERT",
		"data": map[string]any{
			"severity": "HIGH",
			"reason":   "Test fallback admin chat ID",
		},
	}
	body, _ := json.Marshal(payload)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/test-send", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testKeys.AdminToken(t))
	req.Header.Set("Content-Type", "application/json")

	resp := testRequest(e, req)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	if mockTelegram.Count() != 1 {
		t.Errorf("expected 1 telegram sent, got %d", mockTelegram.Count())
	}
	last, _ := mockTelegram.LastMessage()
	if last.ChatID != "123456789" {
		t.Errorf("expected fallback chatID 123456789, got %s", last.ChatID)
	}
}

func TestSendTestNotification_ValidationErrors(t *testing.T) {
	e, _, _, _ := setupTestApp(t)

	bodyMissingRecipient, _ := json.Marshal(map[string]any{
		"channel": "EMAIL",
	})
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/test-send", bytes.NewReader(bodyMissingRecipient))
	req1.Header.Set("Authorization", "Bearer "+testKeys.AdminToken(t))
	req1.Header.Set("Content-Type", "application/json")
	resp1 := testRequest(e, req1)
	if resp1.StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 Bad Request for missing recipient, got %d", resp1.StatusCode)
	}

	bodyInvalidChannel, _ := json.Marshal(map[string]any{
		"channel":   "SMS",
		"recipient": "+1234567890",
	})
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/test-send", bytes.NewReader(bodyInvalidChannel))
	req2.Header.Set("Authorization", "Bearer "+testKeys.AdminToken(t))
	req2.Header.Set("Content-Type", "application/json")
	resp2 := testRequest(e, req2)
	if resp2.StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 Bad Request for unsupported channel, got %d", resp2.StatusCode)
	}

	req3 := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/test-send", bytes.NewReader([]byte("{invalid-json")))
	req3.Header.Set("Authorization", "Bearer "+testKeys.AdminToken(t))
	req3.Header.Set("Content-Type", "application/json")
	resp3 := testRequest(e, req3)
	if resp3.StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 Bad Request for invalid json, got %d", resp3.StatusCode)
	}
}

func TestSendTestNotification_ServiceError(t *testing.T) {
	e, _, mockEmail, _ := setupTestApp(t)
	mockEmail.SetSimulateError(errors.New("simulated smtp outage"))

	payload := map[string]any{
		"recipient": "trader@example.com",
		"template":  "WALLET_OTP",
	}
	body, _ := json.Marshal(payload)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/test-send", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testKeys.AdminToken(t))
	req.Header.Set("Content-Type", "application/json")

	resp := testRequest(e, req)
	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("expected 500 Internal Server Error, got %d", resp.StatusCode)
	}
}

func TestPreviewTemplate_WalletOtp(t *testing.T) {
	e, _, _, _ := setupTestApp(t)

	payload := map[string]any{
		"template": "WALLET_OTP",
		"data": map[string]any{
			"otp_code":        "112233",
			"expired_minutes": 10,
		},
	}
	body, _ := json.Marshal(payload)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/preview", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testKeys.AdminToken(t))
	req.Header.Set("Content-Type", "application/json")

	resp := testRequest(e, req)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	respBody, _ := io.ReadAll(resp.Body)
	var res map[string]any
	_ = json.Unmarshal(respBody, &res)
	data := res["data"].(map[string]any)

	if !strings.Contains(data["html_body"].(string), "112233") {
		t.Errorf("expected HTML body to contain OTP 112233, got: %v", data["html_body"])
	}
	if !strings.Contains(data["text_body"].(string), "112233") {
		t.Errorf("expected text body to contain OTP 112233, got: %v", data["text_body"])
	}
}

func TestPreviewTemplate_PayoutReceipt(t *testing.T) {
	e, _, _, _ := setupTestApp(t)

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
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	respBody, _ := io.ReadAll(resp.Body)
	var res map[string]any
	_ = json.Unmarshal(respBody, &res)
	data := res["data"].(map[string]any)

	if !strings.Contains(data["html_body"].(string), "150.000000") {
		t.Errorf("expected HTML body to contain amount 150.000000, got: %v", data["html_body"])
	}
}

func TestPreviewTemplate_AdminAlert(t *testing.T) {
	e, _, _, _ := setupTestApp(t)

	payload := map[string]any{
		"template": "ADMIN_ALERT",
		"data": map[string]any{
			"severity":      "HIGH",
			"reason":        "Database read replica lag exceeded 60s",
			"withdrawal_id": "w-55555",
			"tx_hash":       "0x9876543210",
		},
	}
	body, _ := json.Marshal(payload)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/preview", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testKeys.AdminToken(t))
	req.Header.Set("Content-Type", "application/json")

	resp := testRequest(e, req)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	respBody, _ := io.ReadAll(resp.Body)
	var res map[string]any
	_ = json.Unmarshal(respBody, &res)
	data := res["data"].(map[string]any)

	if !strings.Contains(data["html_body"].(string), "Database read replica lag") {
		t.Errorf("expected HTML body to contain alert reason, got: %v", data["html_body"])
	}

	tgHTML, ok := data["telegram_html"].(string)
	if !ok || !strings.Contains(tgHTML, "<b>[ZENTRIX ADMIN ALERT]</b>") || !strings.Contains(tgHTML, "Database read replica lag") {
		t.Errorf("expected telegram_html preview, got: %v", tgHTML)
	}
}

func TestPreviewTemplate_ValidationErrors(t *testing.T) {
	e, _, _, _ := setupTestApp(t)

	bodyMissingTemplate, _ := json.Marshal(map[string]any{
		"data": map[string]any{"reason": "test"},
	})
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/preview", bytes.NewReader(bodyMissingTemplate))
	req1.Header.Set("Authorization", "Bearer "+testKeys.AdminToken(t))
	req1.Header.Set("Content-Type", "application/json")
	resp1 := testRequest(e, req1)
	if resp1.StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 Bad Request for missing template, got %d", resp1.StatusCode)
	}

	bodyMissingOtp, _ := json.Marshal(map[string]any{
		"template": "WALLET_OTP",
		"data":     map[string]any{},
	})
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/preview", bytes.NewReader(bodyMissingOtp))
	req2.Header.Set("Authorization", "Bearer "+testKeys.AdminToken(t))
	req2.Header.Set("Content-Type", "application/json")
	resp2 := testRequest(e, req2)
	if resp2.StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 Bad Request for missing required template data, got %d", resp2.StatusCode)
	}

	req3 := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/preview", bytes.NewReader([]byte("{bad-json")))
	req3.Header.Set("Authorization", "Bearer "+testKeys.AdminToken(t))
	req3.Header.Set("Content-Type", "application/json")
	resp3 := testRequest(e, req3)
	if resp3.StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 Bad Request for invalid json, got %d", resp3.StatusCode)
	}
}

func TestSwaggerEndpoint(t *testing.T) {
	e, _, _, _ := setupTestApp(t)

	req := httptest.NewRequest(http.MethodGet, "/swagger/notification/index.html", nil)
	resp := testRequest(e, req)

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK for swagger UI, got %d", resp.StatusCode)
	}
}

func TestNotificationRoutesRequireAdmin(t *testing.T) {
	e, _, _, _ := setupTestApp(t)

	endpoints := []struct {
		name    string
		path    string
		payload any
	}{
		{
			name: "test-send",
			path: "/api/v1/notifications/test-send",
			payload: map[string]any{
				"recipient": "admin@example.com",
				"template":  "WALLET_OTP",
			},
		},
		{
			name: "preview",
			path: "/api/v1/notifications/preview",
			payload: map[string]any{
				"template": "WALLET_OTP",
				"data":     map[string]any{"otp_code": "123456"},
			},
		},
	}

	for _, ep := range endpoints {
		bodyBytes, _ := json.Marshal(ep.payload)

		reqNoToken := httptest.NewRequest(http.MethodPost, ep.path, bytes.NewReader(bodyBytes))
		reqNoToken.Header.Set("Content-Type", "application/json")
		respNoToken := testRequest(e, reqNoToken)
		if respNoToken.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s with no token: expected 401, got %d", ep.name, respNoToken.StatusCode)
		}

		reqMalformedToken := httptest.NewRequest(http.MethodPost, ep.path, bytes.NewReader(bodyBytes))
		reqMalformedToken.Header.Set("Content-Type", "application/json")
		reqMalformedToken.Header.Set("Authorization", "Bearer not-a-valid-jwt-token")
		respMalformedToken := testRequest(e, reqMalformedToken)
		if respMalformedToken.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s with malformed token: expected 401, got %d", ep.name, respMalformedToken.StatusCode)
		}

		reqUserToken := httptest.NewRequest(http.MethodPost, ep.path, bytes.NewReader(bodyBytes))
		reqUserToken.Header.Set("Content-Type", "application/json")
		reqUserToken.Header.Set("Authorization", "Bearer "+testKeys.UserToken(t))
		respUserToken := testRequest(e, reqUserToken)
		if respUserToken.StatusCode != http.StatusForbidden {
			t.Errorf("%s with user token: expected 403, got %d", ep.name, respUserToken.StatusCode)
		}

		reqAdminToken := httptest.NewRequest(http.MethodPost, ep.path, bytes.NewReader(bodyBytes))
		reqAdminToken.Header.Set("Content-Type", "application/json")
		reqAdminToken.Header.Set("Authorization", "Bearer "+testKeys.AdminToken(t))
		respAdminToken := testRequest(e, reqAdminToken)
		if respAdminToken.StatusCode != http.StatusOK {
			t.Errorf("%s with admin token: expected 200, got %d", ep.name, respAdminToken.StatusCode)
		}
	}
}
