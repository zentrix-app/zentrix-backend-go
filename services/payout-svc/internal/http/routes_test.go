package http_test

import (
	"encoding/json"
	"errors"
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
	svcHttp "github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/http"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/testutil"
)

type routesTestSuite struct {
	router    *echo.Echo
	keys      *jwttest.Pair
	repo      *testutil.MockPayoutRepository
	payoutSvc service.PayoutService
}

func setupRoutesTestSuite(t *testing.T) *routesTestSuite {
	t.Helper()
	e := echo.New()
	keys := jwttest.NewPair(t)
	log := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{Level: "info", Stdout: false}))
	mockChain := blockchain.NewMockChainClient(log)
	mockRepo := testutil.NewMockPayoutRepository()

	payoutSvc := service.NewPayoutService(mockRepo, mockChain, nil, "status", "notif", 15, 2*time.Hour, log)
	svcHttp.SetupRoutes(e, payoutSvc, "mock", log, keys.Verifier)

	return &routesTestSuite{
		router:    e,
		keys:      keys,
		repo:      mockRepo,
		payoutSvc: payoutSvc,
	}
}

func doRequest(e *echo.Echo, method, path, token string) (int, map[string]any) {
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body
}

func TestRoutes_PublicHealthProbes(t *testing.T) {
	s := setupRoutesTestSuite(t)
	healthEndpoints := []string{"/health", "/api/v1/health", "/api/v1/payouts/health"}

	for _, ep := range healthEndpoints {
		code, body := doRequest(s.router, http.MethodGet, ep, "")
		if code != http.StatusOK {
			t.Errorf("%s returned %d, want 200", ep, code)
		}
		data, ok := body["data"].(map[string]any)
		if !ok || data["service"] != "payout-svc" || data["status"] != "UP" {
			t.Errorf("%s unexpected payload: %v", ep, body)
		}
	}
}

func TestRoutes_Unauthenticated_RejectedWith401(t *testing.T) {
	s := setupRoutesTestSuite(t)
	dummyID := uuid.New().String()

	protected := []struct{ method, path string }{
		{http.MethodGet, "/api/v1/payouts/" + dummyID},
		{http.MethodGet, "/api/v1/payouts/hot-wallet/balance"},
		{http.MethodPost, "/api/v1/payouts/" + dummyID + "/retry"},
	}

	for _, p := range protected {
		code, _ := doRequest(s.router, p.method, p.path, "")
		if code != http.StatusUnauthorized {
			t.Errorf("%s %s without token returned %d, want 401", p.method, p.path, code)
		}

		codeGarbage, _ := doRequest(s.router, p.method, p.path, "invalid.token.here")
		if codeGarbage != http.StatusUnauthorized {
			t.Errorf("%s %s with garbage token returned %d, want 401", p.method, p.path, codeGarbage)
		}
	}
}

func TestRoutes_PayoutStatus_IDOR_Isolation(t *testing.T) {
	s := setupRoutesTestSuite(t)
	ctx := t.Context()

	tenantA := uuid.New()
	userA := uuid.New()
	tenantB := uuid.New()
	userB := uuid.New()
	withdrawalID := uuid.New()

	_ = s.repo.Create(ctx, &entity.TrackedPayout{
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

	tokUserA, _ := s.keys.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID: 1, TenantID: tenantA, TenantUserID: userA, Role: "F1",
	})
	tokCrossTenant, _ := s.keys.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID: 2, TenantID: tenantB, TenantUserID: userB, Role: "F1",
	})
	tokSameTenantDiffUser, _ := s.keys.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID: 3, TenantID: tenantA, TenantUserID: userB, Role: "F2",
	})

	path := "/api/v1/payouts/" + withdrawalID.String()

	t.Run("Owner access succeeds with 200 OK", func(t *testing.T) {
		code, body := doRequest(s.router, http.MethodGet, path, tokUserA)
		if code != http.StatusOK {
			t.Fatalf("expected 200 OK for owner, got %d", code)
		}
		data := body["data"].(map[string]any)
		if data["withdrawal_id"] != withdrawalID.String() {
			t.Errorf("expected withdrawal_id %s, got %v", withdrawalID, data["withdrawal_id"])
		}
	})

	t.Run("Cross-tenant user access fails with 403 Forbidden (IDOR)", func(t *testing.T) {
		code, _ := doRequest(s.router, http.MethodGet, path, tokCrossTenant)
		if code != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for cross-tenant IDOR attack, got %d", code)
		}
	})

	t.Run("Same-tenant different user access fails with 403 Forbidden (IDOR)", func(t *testing.T) {
		code, _ := doRequest(s.router, http.MethodGet, path, tokSameTenantDiffUser)
		if code != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for same-tenant diff-user IDOR attack, got %d", code)
		}
	})

	t.Run("Admin operator bypasses IDOR and gets 200 OK", func(t *testing.T) {
		code, body := doRequest(s.router, http.MethodGet, path, s.keys.AdminToken(t))
		if code != http.StatusOK {
			t.Fatalf("expected 200 OK for admin viewing any payout, got %d", code)
		}
		data := body["data"].(map[string]any)
		if data["withdrawal_id"] != withdrawalID.String() {
			t.Errorf("admin received wrong withdrawal_id: %v", data["withdrawal_id"])
		}
	})

	t.Run("Invalid UUID parameter returns 400 Bad Request", func(t *testing.T) {
		code, body := doRequest(s.router, http.MethodGet, "/api/v1/payouts/not-a-valid-uuid", tokUserA)
		if code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request for malformed UUID, got %d", code)
		}
		if body["message"] != "invalid withdrawal_id" {
			t.Errorf("expected message 'invalid withdrawal_id', got: %v", body["message"])
		}
	})

	t.Run("Non-existent UUID returns 404 Not Found", func(t *testing.T) {
		missingID := uuid.New().String()
		code, body := doRequest(s.router, http.MethodGet, "/api/v1/payouts/"+missingID, tokUserA)
		if code != http.StatusNotFound {
			t.Fatalf("expected 404 Not Found for missing payout, got %d", code)
		}
		if body["message"] != "payout transaction not found" {
			t.Errorf("expected message 'payout transaction not found', got: %v", body["message"])
		}
	})

	t.Run("Unexpected database error returns 500 Internal Server Error", func(t *testing.T) {
		s.repo.SetFindByIDError(errors.New("simulated postgres connection reset"))
		defer s.repo.SetFindByIDError(nil)

		code, body := doRequest(s.router, http.MethodGet, path, tokUserA)
		if code != http.StatusInternalServerError {
			t.Fatalf("expected 500 Internal Server Error for db error, got %d", code)
		}
		if body["message"] != "failed to query payout transaction" {
			t.Errorf("expected message 'failed to query payout transaction', got: %v", body["message"])
		}
	})
}

func TestRoutes_AdminOnlyEndpoints_RejectNonAdmin(t *testing.T) {
	s := setupRoutesTestSuite(t)
	userTok := s.keys.UserToken(t)
	adminTok := s.keys.AdminToken(t)
	dummyID := uuid.New().String()

	adminEndpoints := []struct{ method, path string }{
		{http.MethodGet, "/api/v1/payouts/hot-wallet/balance"},
		{http.MethodPost, "/api/v1/payouts/" + dummyID + "/retry"},
	}

	for _, ep := range adminEndpoints {
		t.Run("User token rejected on "+ep.path, func(t *testing.T) {
			code, _ := doRequest(s.router, ep.method, ep.path, userTok)
			if code != http.StatusForbidden {
				t.Errorf("expected 403 Forbidden for user on %s %s, got %d", ep.method, ep.path, code)
			}
		})

		t.Run("Admin token allowed on "+ep.path, func(t *testing.T) {
			code, _ := doRequest(s.router, ep.method, ep.path, adminTok)
			if ep.path == "/api/v1/payouts/hot-wallet/balance" && code != http.StatusOK {
				t.Errorf("expected 200 OK for admin on hot-wallet/balance, got %d", code)
			}
			if code == http.StatusForbidden || code == http.StatusUnauthorized {
				t.Errorf("admin was unauthorized/forbidden on %s: %d", ep.path, code)
			}
		})
	}

	t.Run("Admin retry with invalid UUID returns 400 Bad Request", func(t *testing.T) {
		code, body := doRequest(s.router, http.MethodPost, "/api/v1/payouts/not-a-uuid/retry", adminTok)
		if code != http.StatusBadRequest {
			t.Errorf("expected 400 Bad Request, got %d", code)
		}
		if body["message"] != "invalid withdrawal_id" {
			t.Errorf("expected message 'invalid withdrawal_id', got: %v", body["message"])
		}
	})

	t.Run("Admin retry with non-existent UUID returns 404 Not Found", func(t *testing.T) {
		missingID := uuid.New().String()
		code, body := doRequest(s.router, http.MethodPost, "/api/v1/payouts/"+missingID+"/retry", adminTok)
		if code != http.StatusNotFound {
			t.Errorf("expected 404 Not Found, got %d", code)
		}
		if body["message"] != "payout transaction not found" {
			t.Errorf("expected message 'payout transaction not found', got: %v", body["message"])
		}
	})
}
