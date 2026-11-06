package http

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/blockchain"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/testutil"
)

var testKeys *jwttest.Pair

func setupTestApp(t *testing.T) (*echo.Echo, service.PayoutService, *testutil.MockPayoutRepository) {
	e := echo.New()
	testKeys = jwttest.NewPair(t)
	log := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{Level: "info", Stdout: false}))
	mockChain := blockchain.NewMockChainClient(log)
	mockRepo := testutil.NewMockPayoutRepository()
	payoutSvc := service.NewPayoutService(mockRepo, mockChain, nil, "status", "notif", 15, 2*time.Hour, log)

	SetupRoutes(e, payoutSvc, "mock", log, testKeys.Verifier)
	return e, payoutSvc, mockRepo
}

func testRequest(e *echo.Echo, req *http.Request) *http.Response {
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec.Result()
}

func TestHealthCheck(t *testing.T) {
	e, _, _ := setupTestApp(t)

	endpoints := []string{"/health", "/api/v1/health", "/api/v1/payouts/health"}
	for _, ep := range endpoints {
		req := httptest.NewRequest(http.MethodGet, ep, nil)
		resp := testRequest(e, req)

		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s: expected 200 OK, got %d", ep, resp.StatusCode)
		}

		body, _ := io.ReadAll(resp.Body)
		var res map[string]any
		if err := json.Unmarshal(body, &res); err != nil {
			t.Fatalf("failed to parse json response: %v", err)
		}

		data, ok := res["data"].(map[string]any)
		if !ok || data["service"] != "payout-svc" || data["status"] != "UP" {
			t.Errorf("unexpected health body: %v", data)
		}
	}
}

func TestGetHotWalletBalance(t *testing.T) {
	e, _, _ := setupTestApp(t)

	// Admin token -> 200
	req := httptest.NewRequest(http.MethodGet, "/api/v1/payouts/hot-wallet/balance", nil)
	req.Header.Set("Authorization", "Bearer "+testKeys.AdminToken(t))
	resp := testRequest(e, req)

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK, got %d", resp.StatusCode)
	}

	body, _ := io.ReadAll(resp.Body)
	var res map[string]any
	_ = json.Unmarshal(body, &res)

	data := res["data"].(map[string]any)
	if data["network"] != "BNB Smart Chain (BEP-20)" {
		t.Errorf("unexpected network: %v", data["network"])
	}

	// User token -> 403
	reqUser := httptest.NewRequest(http.MethodGet, "/api/v1/payouts/hot-wallet/balance", nil)
	reqUser.Header.Set("Authorization", "Bearer "+testKeys.UserToken(t))
	respUser := testRequest(e, reqUser)
	if respUser.StatusCode != http.StatusForbidden {
		t.Errorf("expected 403 Forbidden for user token, got %d", respUser.StatusCode)
	}

	// No token -> 401
	reqNoToken := httptest.NewRequest(http.MethodGet, "/api/v1/payouts/hot-wallet/balance", nil)
	respNoToken := testRequest(e, reqNoToken)
	if respNoToken.StatusCode != http.StatusUnauthorized {
		t.Errorf("expected 401 Unauthorized for missing token, got %d", respNoToken.StatusCode)
	}
}

func TestGetPayoutStatusAndRetry(t *testing.T) {
	e, payoutSvc, _ := setupTestApp(t)
	ctx := t.Context()

	withdrawalID := uuid.New()
	tenantID := uuid.New()
	userID := uuid.New()
	reqEvent := &entity.WithdrawalRequestEvent{
		WithdrawalID:   withdrawalID,
		TenantID:       tenantID,
		TenantUserID:   userID,
		RecipientEmail: "trader@example.com",
		ToAddress:      "0x1234567890123456789012345678901234567890",
		ReceiveAmount:  decimal.NewFromFloat(100.0),
		Network:        "BEP20",
	}

	// Process initial withdrawal
	if err := payoutSvc.ProcessWithdrawalRequest(ctx, reqEvent); err != nil {
		t.Fatalf("failed to process withdrawal request: %v", err)
	}

	// 1. Query status via HTTP as Admin
	req := httptest.NewRequest(http.MethodGet, "/api/v1/payouts/"+withdrawalID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+testKeys.AdminToken(t))
	resp := testRequest(e, req)

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK, got %d", resp.StatusCode)
	}

	// 2. Query non-existent ID
	reqNotFound := httptest.NewRequest(http.MethodGet, "/api/v1/payouts/"+uuid.New().String(), nil)
	reqNotFound.Header.Set("Authorization", "Bearer "+testKeys.AdminToken(t))
	respNotFound := testRequest(e, reqNotFound)

	if respNotFound.StatusCode != http.StatusNotFound {
		t.Errorf("expected 404 Not Found, got %d", respNotFound.StatusCode)
	}
}

func TestGetPayoutStatus_IDOR_Enforcement(t *testing.T) {
	e, _, repo := setupTestApp(t)
	ctx := t.Context()

	tenantA := uuid.New()
	userA := uuid.New()
	tenantB := uuid.New()
	userB := uuid.New()
	withdrawalID := uuid.New()

	_ = repo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  withdrawalID,
		TenantID:      tenantA,
		TenantUserID:  userA,
		ToAddress:     "0x1111111111111111111111111111111111111111",
		ReceiveAmount: decimal.NewFromInt(100),
		TxHash:        "0xabc",
		Status:        contracts.WithdrawalStatusBroadcast,
		BroadcastAt:   time.Now().UTC(),
		UpdatedAt:     time.Now().UTC(),
	})

	tokOwner, err := testKeys.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID: 1, TenantID: tenantA, TenantUserID: userA, Role: "F1",
	})
	if err != nil {
		t.Fatalf("failed to generate owner token: %v", err)
	}

	tokDiffTenant, _ := testKeys.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID: 2, TenantID: tenantB, TenantUserID: userB, Role: "F1",
	})

	tokSameTenantDiffUser, _ := testKeys.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID: 3, TenantID: tenantA, TenantUserID: userB, Role: "F2",
	})

	path := "/api/v1/payouts/" + withdrawalID.String()

	t.Run("Owner access succeeds with 200 OK", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+tokOwner)
		resp := testRequest(e, req)

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK for owner, got %d", resp.StatusCode)
		}
		body, _ := io.ReadAll(resp.Body)
		var res map[string]any
		_ = json.Unmarshal(body, &res)
		data := res["data"].(map[string]any)
		if data["withdrawal_id"] != withdrawalID.String() {
			t.Errorf("expected withdrawal_id %s, got %v", withdrawalID, data["withdrawal_id"])
		}
	})

	t.Run("Cross-tenant user access fails with 403 Forbidden (IDOR)", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+tokDiffTenant)
		resp := testRequest(e, req)

		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for cross-tenant IDOR, got %d", resp.StatusCode)
		}
	})

	t.Run("Same-tenant different user access fails with 403 Forbidden (IDOR)", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+tokSameTenantDiffUser)
		resp := testRequest(e, req)

		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for same-tenant diff-user IDOR, got %d", resp.StatusCode)
		}
	})

	t.Run("Admin operator bypasses IDOR and gets 200 OK", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+testKeys.AdminToken(t))
		resp := testRequest(e, req)

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK for admin viewing any payout, got %d", resp.StatusCode)
		}
		body, _ := io.ReadAll(resp.Body)
		var res map[string]any
		_ = json.Unmarshal(body, &res)
		data := res["data"].(map[string]any)
		if data["withdrawal_id"] != withdrawalID.String() {
			t.Errorf("expected withdrawal_id %s, got %v", withdrawalID, data["withdrawal_id"])
		}
	})

	t.Run("Invalid UUID parameter returns 400 Bad Request", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/payouts/not-a-uuid", nil)
		req.Header.Set("Authorization", "Bearer "+tokOwner)
		resp := testRequest(e, req)

		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d", resp.StatusCode)
		}
	})

	t.Run("Non-existent UUID returns 404 Not Found", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/payouts/"+uuid.New().String(), nil)
		req.Header.Set("Authorization", "Bearer "+tokOwner)
		resp := testRequest(e, req)

		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("expected 404 Not Found, got %d", resp.StatusCode)
		}
	})

	t.Run("Unexpected database error returns 500 Internal Server Error", func(t *testing.T) {
		repo.SetFindByIDError(errors.New("simulated postgres connection reset"))
		defer repo.SetFindByIDError(nil)

		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+tokOwner)
		resp := testRequest(e, req)

		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("expected 500 Internal Server Error, got %d", resp.StatusCode)
		}

		body, _ := io.ReadAll(resp.Body)
		var res map[string]any
		_ = json.Unmarshal(body, &res)
		if res["message"] != "failed to query payout transaction" {
			t.Errorf("expected message 'failed to query payout transaction', got: %v", res["message"])
		}
	})

	t.Run("Unauthenticated request returns 401 Unauthorized", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		resp := testRequest(e, req)

		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized, got %d", resp.StatusCode)
		}
	})
}

func TestRetryPayout_AdminAndStatuses(t *testing.T) {
	e, _, repo := setupTestApp(t)
	ctx := t.Context()

	tenantID := uuid.New()
	userID := uuid.New()

	// 1. Payout in NEEDS_REVIEW
	payoutNeedsReview := uuid.New()
	_ = repo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  payoutNeedsReview,
		TenantID:      tenantID,
		TenantUserID:  userID,
		ToAddress:     "0x1234567890123456789012345678901234567890",
		ReceiveAmount: decimal.NewFromInt(50),
		Status:        contracts.WithdrawalStatusNeedsReview,
		UpdatedAt:     time.Now().UTC(),
	})

	// 2. Payout in CONFIRMED
	payoutConfirmed := uuid.New()
	_ = repo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  payoutConfirmed,
		TenantID:      tenantID,
		TenantUserID:  userID,
		ToAddress:     "0x1234567890123456789012345678901234567890",
		ReceiveAmount: decimal.NewFromInt(50),
		Status:        contracts.WithdrawalStatusConfirmed,
		UpdatedAt:     time.Now().UTC(),
	})

	// 3. Payout in BROADCAST
	payoutBroadcast := uuid.New()
	_ = repo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  payoutBroadcast,
		TenantID:      tenantID,
		TenantUserID:  userID,
		ToAddress:     "0x1234567890123456789012345678901234567890",
		ReceiveAmount: decimal.NewFromInt(50),
		Status:        contracts.WithdrawalStatusBroadcast,
		UpdatedAt:     time.Now().UTC(),
	})

	adminTok := testKeys.AdminToken(t)
	userTok := testKeys.UserToken(t)

	t.Run("User token rejected with 403 Forbidden", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/payouts/"+payoutNeedsReview.String()+"/retry", nil)
		req.Header.Set("Authorization", "Bearer "+userTok)
		resp := testRequest(e, req)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for user token, got %d", resp.StatusCode)
		}
	})

	t.Run("Invalid UUID returns 400 Bad Request", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/payouts/not-a-valid-uuid/retry", nil)
		req.Header.Set("Authorization", "Bearer "+adminTok)
		resp := testRequest(e, req)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d", resp.StatusCode)
		}
	})

	t.Run("Non-existent payout returns 404 Not Found", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/payouts/"+uuid.New().String()+"/retry", nil)
		req.Header.Set("Authorization", "Bearer "+adminTok)
		resp := testRequest(e, req)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("expected 404 Not Found, got %d", resp.StatusCode)
		}
	})

	t.Run("Confirmed payout retry returns 400 Bad Request", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/payouts/"+payoutConfirmed.String()+"/retry", nil)
		req.Header.Set("Authorization", "Bearer "+adminTok)
		resp := testRequest(e, req)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request for confirmed payout, got %d", resp.StatusCode)
		}
	})

	t.Run("Broadcasting payout retry returns 400 Bad Request", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/payouts/"+payoutBroadcast.String()+"/retry", nil)
		req.Header.Set("Authorization", "Bearer "+adminTok)
		resp := testRequest(e, req)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request for broadcasting payout, got %d", resp.StatusCode)
		}
	})

	t.Run("NeedsReview payout retry succeeds with 200 OK and RetryPayoutResponse", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/payouts/"+payoutNeedsReview.String()+"/retry", nil)
		req.Header.Set("Authorization", "Bearer "+adminTok)
		resp := testRequest(e, req)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK for retry of NEEDS_REVIEW payout, got %d", resp.StatusCode)
		}

		body, _ := io.ReadAll(resp.Body)
		var res map[string]any
		_ = json.Unmarshal(body, &res)

		data := res["data"].(map[string]any)
		if data["withdrawal_id"] != payoutNeedsReview.String() || data["status"] != contracts.WithdrawalStatusBroadcast {
			t.Errorf("unexpected RetryPayoutResponse: %v", data)
		}
	})
}

func TestSwaggerEndpoint(t *testing.T) {
	e, _, _ := setupTestApp(t)

	req := httptest.NewRequest(http.MethodGet, "/swagger/index.html", nil)
	resp := testRequest(e, req)

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK for swagger UI, got %d", resp.StatusCode)
	}
}

func TestPayoutRoutesRequireAdmin(t *testing.T) {
	e, _, _ := setupTestApp(t)
	paths := []struct{ method, path string }{
		{"GET", "/api/v1/payouts/hot-wallet/balance"},
		{"POST", "/api/v1/payouts/" + uuid.New().String() + "/retry"},
	}
	for _, p := range paths {
		for name, token := range map[string]string{"no token": "", "user token": testKeys.UserToken(t)} {
			req := httptest.NewRequest(p.method, p.path, nil)
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			resp := testRequest(e, req)
			if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
				t.Errorf("%s %s with %s: status %d", p.method, p.path, name, resp.StatusCode)
			}
		}
	}
}
