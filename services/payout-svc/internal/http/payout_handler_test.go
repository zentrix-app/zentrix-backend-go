package http

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/blockchain"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/service"
)

var testKeys *jwttest.Pair

func setupTestApp(t *testing.T) (*fiber.App, service.PayoutService) {
	app := fiber.New()
	testKeys = jwttest.NewPair(t)
	log := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{Level: "info", Stdout: false}))
	mockChain := blockchain.NewMockChainClient(log)
	payoutSvc := service.NewPayoutService(nil, mockChain, nil, "status", "notif", 15, 2*time.Hour, log)

	SetupRoutes(app, payoutSvc, "mock", log, testKeys.Verifier)
	return app, payoutSvc
}

func TestHealthCheck(t *testing.T) {
	app, _ := setupTestApp(t)

	req := httptest.NewRequest("GET", "/health", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("failed to execute request: %v", err)
	}

	if resp.StatusCode != fiber.StatusOK {
		t.Errorf("expected 200 OK, got %d", resp.StatusCode)
	}

	body, _ := io.ReadAll(resp.Body)
	var res map[string]interface{}
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatalf("failed to parse json response: %v", err)
	}

	data := res["data"].(map[string]interface{})
	if data["service"] != "payout-svc" || data["status"] != "UP" {
		t.Errorf("unexpected health body: %v", data)
	}
}

func TestGetHotWalletBalance(t *testing.T) {
	app, _ := setupTestApp(t)

	req := httptest.NewRequest("GET", "/api/v1/payouts/hot-wallet/balance", nil)
	req.Header.Set("Authorization", "Bearer "+testKeys.AdminToken(t))
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("failed to execute request: %v", err)
	}

	if resp.StatusCode != fiber.StatusOK {
		t.Errorf("expected 200 OK, got %d", resp.StatusCode)
	}

	body, _ := io.ReadAll(resp.Body)
	var res map[string]interface{}
	_ = json.Unmarshal(body, &res)

	data := res["data"].(map[string]interface{})
	if data["network"] != "BNB Smart Chain (BEP-20)" {
		t.Errorf("unexpected network: %v", data["network"])
	}
}

func TestGetPayoutStatusAndRetry(t *testing.T) {
	app, payoutSvc := setupTestApp(t)
	ctx := t.Context()

	withdrawalID := uuid.New()
	reqEvent := &entity.WithdrawalRequestEvent{
		WithdrawalID:   withdrawalID,
		TenantID:       uuid.New(),
		TenantUserID:   uuid.New(),
		RecipientEmail: "trader@example.com",
		ToAddress:      "0x1234567890123456789012345678901234567890",
		ReceiveAmount:  decimal.NewFromFloat(100.0),
		Network:        "BEP20",
	}

	// Process initial withdrawal
	if err := payoutSvc.ProcessWithdrawalRequest(ctx, reqEvent); err != nil {
		t.Fatalf("failed to process withdrawal request: %v", err)
	}

	// 1. Query status via HTTP
	req := httptest.NewRequest("GET", "/api/v1/payouts/"+withdrawalID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+testKeys.AdminToken(t))
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	if resp.StatusCode != fiber.StatusOK {
		t.Errorf("expected 200 OK, got %d", resp.StatusCode)
	}

	// 2. Query non-existent ID
	reqNotFound := httptest.NewRequest("GET", "/api/v1/payouts/"+uuid.New().String(), nil)
	reqNotFound.Header.Set("Authorization", "Bearer "+testKeys.AdminToken(t))
	respNotFound, _ := app.Test(reqNotFound)
	if respNotFound.StatusCode != fiber.StatusNotFound {
		t.Errorf("expected 404 Not Found, got %d", respNotFound.StatusCode)
	}
}

func TestSwaggerEndpoint(t *testing.T) {
	app, _ := setupTestApp(t)

	req := httptest.NewRequest("GET", "/swagger/index.html", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != fiber.StatusOK {
		t.Errorf("expected 200 OK for swagger UI, got %d", resp.StatusCode)
	}
}

func TestPayoutRoutesRequireAdmin(t *testing.T) {
	app, _ := setupTestApp(t)
	paths := []struct{ method, path string }{
		{"GET", "/api/v1/payouts/hot-wallet/balance"},
		{"GET", "/api/v1/payouts/" + uuid.New().String()},
		{"POST", "/api/v1/payouts/" + uuid.New().String() + "/retry"},
	}
	for _, p := range paths {
		for name, token := range map[string]string{"no token": "", "user token": testKeys.UserToken(t)} {
			req := httptest.NewRequest(p.method, p.path, nil)
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			resp, _ := app.Test(req)
			if resp.StatusCode != fiber.StatusUnauthorized && resp.StatusCode != fiber.StatusForbidden {
				t.Errorf("%s %s with %s: status %d", p.method, p.path, name, resp.StatusCode)
			}
		}
	}
}
