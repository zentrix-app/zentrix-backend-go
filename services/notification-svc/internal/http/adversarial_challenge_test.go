package http

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/sender"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
)

// setupAdversarialApp builds an isolated Echo test application with mock senders and adminChatID.
func setupAdversarialApp(t *testing.T) (*echo.Echo, *jwttest.Pair, *sender.MockEmailSender, *sender.MockTelegramSender) {
	e := echo.New()
	pair := jwttest.NewPair(t)
	log := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{Level: "info", Stdout: false}))
	mockEmail := sender.NewMockEmailSender(log)
	mockTelegram := sender.NewMockTelegramSender(log)
	notifSvc := service.NewNotificationService(mockEmail, mockTelegram, nil, "123456789", log)

	SetupRoutes(e, notifSvc, "mock", log, pair.Verifier)
	return e, pair, mockEmail, mockTelegram
}

// ============================================================================
// 1. JWT & AUTHENTICATION ADVERSARIAL STRESS TESTS
// ============================================================================

func TestAdversarial_Auth_TamperedSignature(t *testing.T) {
	e, _, _, _ := setupAdversarialApp(t)

	// Generate an admin token signed by an unauthorized third-party key pair
	untrustedPair := jwttest.NewPair(t)
	untrustedAdminToken := untrustedPair.AdminToken(t)

	endpoints := []string{"/api/v1/notifications/test-send", "/api/v1/notifications/preview"}
	for _, ep := range endpoints {
		req := httptest.NewRequest(http.MethodPost, ep, strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+untrustedAdminToken)
		req.Header.Set("Content-Type", "application/json")

		resp := testRequest(e, req)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("[%s] tampered signature: expected 401, got %d", ep, resp.StatusCode)
		}
	}
}

func TestAdversarial_Auth_ExpiredTokens(t *testing.T) {
	e, _, _, _ := setupAdversarialApp(t)

	// Create an RSA key pair to sign an expired admin token
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	expiredClaims := jwt.MapClaims{
		"iss":        jwttest.KeyID,
		"exp":        time.Now().Add(-2 * time.Hour).Unix(), // Expired 2 hours ago
		"token_type": "access",
		"sub":        "adm-expired",
		"role":       "OPERATOR",
		"is_admin":   true,
	}
	expiredToken, err := jwt.NewWithClaims(jwt.SigningMethodRS256, expiredClaims).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}

	endpoints := []string{"/api/v1/notifications/test-send", "/api/v1/notifications/preview"}
	for _, ep := range endpoints {
		req := httptest.NewRequest(http.MethodPost, ep, strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+expiredToken)
		req.Header.Set("Content-Type", "application/json")

		resp := testRequest(e, req)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("[%s] expired token: expected 401, got %d", ep, resp.StatusCode)
		}
	}
}

func TestAdversarial_Auth_ArbitraryClaimsAndTypeConfusion(t *testing.T) {
	e, pair, _, _ := setupAdversarialApp(t)

	// 1. Admin Refresh Token should NOT grant access to admin endpoints (type confusion attack)
	adminRefresh, err := pair.Signer.GenerateAdminRefreshToken("adm-refresh", "SUPER_ADMIN")
	if err != nil {
		t.Fatal(err)
	}

	// 2. User Refresh Token
	userRefresh, err := pair.Signer.GenerateRefreshToken(security.UserTokenClaims{
		UserID: 10, TenantID: uuid.New(), TenantUserID: uuid.New(), Role: "ADMIN",
	})
	if err != nil {
		t.Fatal(err)
	}

	testCases := []struct {
		name       string
		token      string
		wantStatus int
	}{
		{"admin_refresh_token", adminRefresh, http.StatusUnauthorized},
		{"user_refresh_token", userRefresh, http.StatusUnauthorized},
	}

	endpoints := []string{"/api/v1/notifications/test-send", "/api/v1/notifications/preview"}
	for _, tc := range testCases {
		for _, ep := range endpoints {
			req := httptest.NewRequest(http.MethodPost, ep, strings.NewReader(`{}`))
			req.Header.Set("Authorization", "Bearer "+tc.token)
			req.Header.Set("Content-Type", "application/json")

			resp := testRequest(e, req)
			if resp.StatusCode != tc.wantStatus {
				t.Errorf("[%s - %s] expected %d, got %d", ep, tc.name, tc.wantStatus, resp.StatusCode)
			}
		}
	}
}

func TestAdversarial_Auth_MalformedAndInjectionHeaders(t *testing.T) {
	e, _, _, _ := setupAdversarialApp(t)

	maliciousHeaders := []struct {
		name   string
		header string
	}{
		{"empty_bearer_with_space", "Bearer "},
		{"bearer_no_space", "Bearer"},
		{"lowercase_bearer_whitespace", "bearer   "},
		{"basic_auth_scheme", "Basic YWRtaW46cGFzc3dvcmQ="},
		{"token_scheme", "Token some-opaque-token"},
		{"raw_string_no_scheme", "eyJhbGciOiJSUzI1NiJ9..."},
		{"sql_injection_or_clause", "Bearer ' OR '1'='1"},
		{"sql_injection_comment", "Bearer admin'--"},
		{"sql_injection_drop_table", `Bearer "; DROP TABLE users;--`},
		{"xss_header", `Bearer <script>alert("auth")</script>`},
		{"null_byte_header", "Bearer eyJhbGci\x00OiJSUzI1NiJ9"},
		{"crlf_injection", "Bearer token\r\nInjected-Header: evil"},
		{"double_bearer", "Bearer Bearer eyJhbGciOi..."},
	}

	endpoints := []string{"/api/v1/notifications/test-send", "/api/v1/notifications/preview"}
	for _, ep := range endpoints {
		for _, tc := range maliciousHeaders {
			req := httptest.NewRequest(http.MethodPost, ep, strings.NewReader(`{}`))
			req.Header.Set("Authorization", tc.header)
			req.Header.Set("Content-Type", "application/json")

			resp := testRequest(e, req)
			if resp.StatusCode != http.StatusUnauthorized {
				t.Errorf("[%s - %s] expected 401 Unauthorized, got %d", ep, tc.name, resp.StatusCode)
			}
		}
	}
}

// ============================================================================
// 2. HTTP PAYLOAD SECURITY FUZZING & EDGE CASES
// ============================================================================

func TestAdversarial_Payload_EmptyBody(t *testing.T) {
	e, pair, _, _ := setupAdversarialApp(t)
	token := pair.AdminToken(t)

	endpoints := []string{"/api/v1/notifications/test-send", "/api/v1/notifications/preview"}
	for _, ep := range endpoints {
		// Test with Content-Type: application/json but 0-byte body
		req1 := httptest.NewRequest(http.MethodPost, ep, bytes.NewReader([]byte{}))
		req1.Header.Set("Authorization", "Bearer "+token)
		req1.Header.Set("Content-Type", "application/json")
		resp1 := testRequest(e, req1)
		if resp1.StatusCode != http.StatusBadRequest {
			t.Errorf("[%s] empty body with content-type: expected 400, got %d", ep, resp1.StatusCode)
		}

		// Test without Content-Type and 0-byte body
		req2 := httptest.NewRequest(http.MethodPost, ep, nil)
		req2.Header.Set("Authorization", "Bearer "+token)
		resp2 := testRequest(e, req2)
		if resp2.StatusCode != http.StatusBadRequest {
			t.Errorf("[%s] nil body without content-type: expected 400, got %d", ep, resp2.StatusCode)
		}
	}
}

func TestAdversarial_Payload_InvalidJSONSyntax(t *testing.T) {
	e, pair, _, _ := setupAdversarialApp(t)
	token := pair.AdminToken(t)

	malformedBodies := []struct {
		name string
		body string
	}{
		{"incomplete_json", `{"channel": "EMAIL", "recipient":`},
		{"unbalanced_braces", `{"channel": "EMAIL", "data": { "nested": true ]`},
		{"raw_string", `"just a json string"`},
		{"raw_number", `99999999`},
		{"raw_boolean", `true`},
		{"array_instead_of_object", `[{"channel": "EMAIL"}]`},
		{"null_json", `null`},
		{"non_utf8_garbage", "\xff\xfe\xfd\x00\x01"},
		{"trailing_garbage", `{"channel": "EMAIL"} garbage`},
	}

	endpoints := []string{"/api/v1/notifications/test-send", "/api/v1/notifications/preview"}
	for _, ep := range endpoints {
		for _, tc := range malformedBodies {
			req := httptest.NewRequest(http.MethodPost, ep, strings.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")

			resp := testRequest(e, req)
			if resp.StatusCode != http.StatusBadRequest {
				t.Errorf("[%s - %s] expected 400 Bad Request, got %d", ep, tc.name, resp.StatusCode)
			}
		}
	}
}

func TestAdversarial_Payload_MassivePayload(t *testing.T) {
	e, pair, _, _ := setupAdversarialApp(t)
	token := pair.AdminToken(t)

	// Construct a massive 2.5 MB JSON payload with nested strings and huge maps
	largeString := strings.Repeat("A", 1024*1024*2) // 2MB string
	massivePayload := map[string]any{
		"channel":   "EMAIL",
		"recipient": "large_test@example.com",
		"subject":   "Massive Payload Stress Test",
		"template":  "WALLET_OTP",
		"data": map[string]any{
			"otp_code":        "123456",
			"expired_minutes": 15,
			"huge_field":      largeString,
		},
	}
	bodyBytes, err := json.Marshal(massivePayload)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Massive payload on /api/v1/notifications/test-send
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/test-send", bytes.NewReader(bodyBytes))
	req1.Header.Set("Authorization", "Bearer "+token)
	req1.Header.Set("Content-Type", "application/json")
	resp1 := testRequest(e, req1)

	// Must either process safely or reject without unhandled panic / 500 error
	if resp1.StatusCode != http.StatusOK && resp1.StatusCode != http.StatusBadRequest && resp1.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("test-send massive payload: unexpected status code %d", resp1.StatusCode)
	}

	// 2. Massive payload on /api/v1/notifications/preview
	previewPayload := map[string]any{
		"template": "WALLET_OTP",
		"data": map[string]any{
			"otp_code":        "123456",
			"expired_minutes": 15,
			"huge_field":      largeString,
		},
	}
	bodyPreview, _ := json.Marshal(previewPayload)
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/preview", bytes.NewReader(bodyPreview))
	req2.Header.Set("Authorization", "Bearer "+token)
	req2.Header.Set("Content-Type", "application/json")
	resp2 := testRequest(e, req2)

	if resp2.StatusCode != http.StatusOK && resp2.StatusCode != http.StatusBadRequest && resp2.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("preview massive payload: unexpected status code %d", resp2.StatusCode)
	}
}

// ============================================================================
// 3. TEMPLATE & RECIPIENT EDGE CASES
// ============================================================================

func TestAdversarial_Template_MalformedNames(t *testing.T) {
	e, pair, _, _ := setupAdversarialApp(t)
	token := pair.AdminToken(t)

	// 1. Verify empty template string "" returns 400 Bad Request on /preview
	emptyPreviewPayload := map[string]any{
		"template": "",
		"data":     map[string]any{"message": "Test with empty template"},
	}
	bodyEmpty, _ := json.Marshal(emptyPreviewPayload)
	reqEmpty := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/preview", bytes.NewReader(bodyEmpty))
	reqEmpty.Header.Set("Authorization", "Bearer "+token)
	reqEmpty.Header.Set("Content-Type", "application/json")
	respEmpty := testRequest(e, reqEmpty)
	if respEmpty.StatusCode != http.StatusBadRequest {
		t.Errorf("preview with empty template string: expected 400, got %d", respEmpty.StatusCode)
	}

	malformedTemplates := []string{
		"UNKNOWN_TEMPLATE_12345",
		"'; DROP TABLE templates;--",
		"<script>alert('tmpl')</script>",
		"WALLET_OTP\x00NULLBYTE",
		"WALLET_OTP/../../etc/passwd",
		"   ",
	}

	for _, tmpl := range malformedTemplates {
		// 1. /preview with malformed template:
		// Unknown templates fall back to notifSvc.RenderPreview which returns fallback template
		// or returns 400 Bad Request
		previewPayload := map[string]any{
			"template": tmpl,
			"data":     map[string]any{"message": "Custom test message"},
		}
		body, _ := json.Marshal(previewPayload)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/preview", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp := testRequest(e, req)

		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusBadRequest {
			t.Errorf("preview with malformed template %q: expected 200 or 400, got %d", tmpl, resp.StatusCode)
		}

		// 2. /test-send with malformed template:
		testSendPayload := map[string]any{
			"channel":   "EMAIL",
			"recipient": "admin@example.com",
			"template":  tmpl,
			"data":      map[string]any{"message": "Adversarial test"},
		}
		bodySend, _ := json.Marshal(testSendPayload)
		reqSend := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/test-send", bytes.NewReader(bodySend))
		reqSend.Header.Set("Authorization", "Bearer "+token)
		reqSend.Header.Set("Content-Type", "application/json")
		respSend := testRequest(e, reqSend)

		// Must handle gracefully without panic (200 OK via custom fallback rendering)
		if respSend.StatusCode != http.StatusOK && respSend.StatusCode != http.StatusBadRequest {
			t.Errorf("test-send with template %q: unexpected status %d", tmpl, respSend.StatusCode)
		}
	}
}

func TestAdversarial_Recipient_EmailValidationEdgeCases(t *testing.T) {
	e, pair, _, _ := setupAdversarialApp(t)
	token := pair.AdminToken(t)

	invalidRecipients := []struct {
		name      string
		recipient string
	}{
		{"empty_recipient", ""},
		{"whitespace_only", "   \t\n  "},
	}

	for _, tc := range invalidRecipients {
		payload := map[string]any{
			"channel":   "EMAIL",
			"recipient": tc.recipient,
			"template":  "WALLET_OTP",
		}
		body, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/test-send", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")

		resp := testRequest(e, req)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("test-send with %s: expected 400 Bad Request, got %d", tc.name, resp.StatusCode)
		}
	}
}

func TestAdversarial_Recipient_TelegramFallbackToAdminChatID(t *testing.T) {
	e, pair, _, mockTelegram := setupAdversarialApp(t)
	token := pair.AdminToken(t)

	fallbackCases := []struct {
		name      string
		recipient string
	}{
		{"empty_recipient", ""},
		{"whitespace_recipient", "    "},
		{"alias_admin_alert_group", "admin-alert-group"},
	}

	for _, tc := range fallbackCases {
		mockTelegram.Reset()
		payload := map[string]any{
			"channel":   "TELEGRAM",
			"recipient": tc.recipient,
			"template":  "ADMIN_ALERT",
			"data": map[string]any{
				"severity": "CRITICAL",
				"reason":   "Adversarial fallback verification for " + tc.name,
			},
		}
		body, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/test-send", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")

		resp := testRequest(e, req)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("[%s] expected 200 OK, got %d", tc.name, resp.StatusCode)
		}

		if mockTelegram.Count() != 1 {
			t.Errorf("[%s] expected 1 telegram sent, got %d", tc.name, mockTelegram.Count())
		}
		last, ok := mockTelegram.LastMessage()
		if !ok || last.ChatID != "123456789" {
			t.Errorf("[%s] expected delivery to configured adminChatID 123456789, got %s", tc.name, last.ChatID)
		}
	}
}

func TestAdversarial_Payload_NegativeAndNilDataValues(t *testing.T) {
	e, pair, mockEmail, _ := setupAdversarialApp(t)
	token := pair.AdminToken(t)

	// Test nil and negative values in data map
	dataEdgeCases := []struct {
		name     string
		template string
		data     map[string]any
	}{
		{
			name:     "wallet_otp_negative_expired",
			template: "WALLET_OTP",
			data: map[string]any{
				"otp_code":        "998877",
				"expired_minutes": -30,
			},
		},
		{
			name:     "payout_receipt_negative_amounts",
			template: "PAYOUT_RECEIPT",
			data: map[string]any{
				"receive_amount": -100.5,
				"amount":         -105.0,
				"fee":            -4.5,
				"wallet_address": nil,
				"tx_hash":        nil,
			},
		},
		{
			name:     "admin_alert_nil_fields",
			template: "ADMIN_ALERT",
			data: map[string]any{
				"severity":      nil,
				"reason":        nil,
				"withdrawal_id": nil,
				"tx_hash":       nil,
			},
		},
		{
			name:     "wallet_otp_nil_data_map",
			template: "WALLET_OTP",
			data:     nil,
		},
	}

	for _, tc := range dataEdgeCases {
		mockEmail.Reset()

		// 1. Verify /preview survives without panic
		previewPayload := map[string]any{
			"template": tc.template,
			"data":     tc.data,
		}
		bodyPrev, _ := json.Marshal(previewPayload)
		reqPrev := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/preview", bytes.NewReader(bodyPrev))
		reqPrev.Header.Set("Authorization", "Bearer "+token)
		reqPrev.Header.Set("Content-Type", "application/json")
		respPrev := testRequest(e, reqPrev)

		// WALLET_OTP with nil data is missing required OTP code -> 400
		if tc.name == "wallet_otp_nil_data_map" {
			if respPrev.StatusCode != http.StatusBadRequest {
				t.Errorf("[%s] preview expected 400, got %d", tc.name, respPrev.StatusCode)
			}
		} else {
			if respPrev.StatusCode != http.StatusOK {
				t.Errorf("[%s] preview expected 200 OK, got %d", tc.name, respPrev.StatusCode)
			}
		}

		// 2. Verify /test-send survives without panic
		sendPayload := map[string]any{
			"channel":   "EMAIL",
			"recipient": "stress@example.com",
			"template":  tc.template,
			"data":      tc.data,
		}
		bodySend, _ := json.Marshal(sendPayload)
		reqSend := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/test-send", bytes.NewReader(bodySend))
		reqSend.Header.Set("Authorization", "Bearer "+token)
		reqSend.Header.Set("Content-Type", "application/json")
		respSend := testRequest(e, reqSend)

		if respSend.StatusCode != http.StatusOK {
			t.Errorf("[%s] test-send expected 200 OK, got %d", tc.name, respSend.StatusCode)
		}
	}
}

// ============================================================================
// 4. CONCURRENCY STRESS ON HTTP ENDPOINTS
// ============================================================================

func TestAdversarial_Concurrency_StressEndpoints(t *testing.T) {
	e, pair, mockEmail, mockTelegram := setupAdversarialApp(t)
	adminToken := pair.AdminToken(t)
	userToken := pair.UserToken(t)

	const concurrency = 80
	var wg sync.WaitGroup
	wg.Add(concurrency)

	errChan := make(chan error, concurrency)

	for i := 0; i < concurrency; i++ {
		idx := i
		go func() {
			defer wg.Done()

			switch idx % 4 {
			case 0:
				// Concurrent valid EMAIL test-send
				payload := map[string]any{
					"channel":   "EMAIL",
					"recipient": fmt.Sprintf("trader_%d@example.com", idx),
					"template":  "WALLET_OTP",
					"data": map[string]any{
						"otp_code": fmt.Sprintf("%06d", idx),
					},
				}
				body, _ := json.Marshal(payload)
				req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/test-send", bytes.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+adminToken)
				req.Header.Set("Content-Type", "application/json")
				resp := testRequest(e, req)
				if resp.StatusCode != http.StatusOK {
					errChan <- fmt.Errorf("email test-send idx %d: expected 200, got %d", idx, resp.StatusCode)
				}

			case 1:
				// Concurrent valid TELEGRAM test-send with fallback chat ID
				payload := map[string]any{
					"channel":  "TELEGRAM",
					"template": "ADMIN_ALERT",
					"data": map[string]any{
						"severity": "HIGH",
						"reason":   fmt.Sprintf("Concurrent stress alert %d", idx),
					},
				}
				body, _ := json.Marshal(payload)
				req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/test-send", bytes.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+adminToken)
				req.Header.Set("Content-Type", "application/json")
				resp := testRequest(e, req)
				if resp.StatusCode != http.StatusOK {
					errChan <- fmt.Errorf("telegram test-send idx %d: expected 200, got %d", idx, resp.StatusCode)
				}

			case 2:
				// Concurrent valid template preview
				payload := map[string]any{
					"template": "ADMIN_ALERT",
					"data": map[string]any{
						"severity": "CRITICAL",
						"reason":   fmt.Sprintf("Concurrent preview %d", idx),
					},
				}
				body, _ := json.Marshal(payload)
				req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/preview", bytes.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+adminToken)
				req.Header.Set("Content-Type", "application/json")
				resp := testRequest(e, req)
				if resp.StatusCode != http.StatusOK {
					errChan <- fmt.Errorf("preview idx %d: expected 200, got %d", idx, resp.StatusCode)
				}

			case 3:
				// Concurrent unauthorized / forbidden attempts (user token)
				payload := map[string]any{
					"recipient": "evil@example.com",
				}
				body, _ := json.Marshal(payload)
				req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/test-send", bytes.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+userToken)
				req.Header.Set("Content-Type", "application/json")
				resp := testRequest(e, req)
				if resp.StatusCode != http.StatusForbidden {
					errChan <- fmt.Errorf("forbidden test-send idx %d: expected 403, got %d", idx, resp.StatusCode)
				}
			}
		}()
	}

	wg.Wait()
	close(errChan)

	var errs []error
	for err := range errChan {
		errs = append(errs, err)
	}

	if len(errs) > 0 {
		t.Fatalf("encountered %d concurrency errors: %v", len(errs), errs[0])
	}

	// Verify counts:
	// idx % 4 == 0 (concurrency/4 emails)
	expectedEmails := concurrency / 4
	if len(mockEmail.GetSentMails()) != expectedEmails {
		t.Errorf("expected %d emails sent, got %d", expectedEmails, len(mockEmail.GetSentMails()))
	}

	// idx % 4 == 1 (concurrency/4 telegrams)
	expectedTelegrams := concurrency / 4
	if mockTelegram.Count() != expectedTelegrams {
		t.Errorf("expected %d telegrams sent, got %d", expectedTelegrams, mockTelegram.Count())
	}
}
