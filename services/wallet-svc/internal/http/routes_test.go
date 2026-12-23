package http

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/testutil"
)

func setupTestRouter(t *testing.T) (*echo.Echo, *jwttest.Pair, *testutil.MockTenantUserRepository) {
	t.Helper()
	e := echo.New()
	keys := jwttest.NewPair(t)
	log := newTestLogger()

	tenantUserRepo := &testutil.MockTenantUserRepository{}

	handlers := Handlers{
		TradeHandler:      NewTradeHandler(log, &mockAffiliateService{}),
		TreeHandler:       NewTreeHandler(log, &mockTreeService{}),
		AgreementHandler:  NewAgreementHandler(log, &mockAgreementService{}),
		WalletHandler:     NewWalletHandler(log, &mockWalletService{}, &mockPayoutWalletService{}),
		WithdrawalHandler: NewWithdrawalHandler(log, &mockWalletService{}),
	}

	SetupRoutes(e, handlers, nil, keys.Verifier, tenantUserRepo, superAdminGuard())
	return e, keys, tenantUserRepo
}

func TestRoutes_PublicHealthCheck(t *testing.T) {
	e, _, _ := setupTestRouter(t)

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var res map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("invalid json response: %v", err)
	}
	data, ok := res["data"].(map[string]any)
	if !ok || data["service"] != "wallet-svc" || data["status"] != "ready" {
		t.Errorf("unexpected health body: %v", res)
	}
}

func TestRoutes_ProtectedEndpointWithoutToken(t *testing.T) {
	e, _, _ := setupTestRouter(t)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/wallet/balances/"+uuid.New().String()+"/"+uuid.New().String(), nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized, got %d", rec.Code)
	}
}

func TestRoutes_AdminOnlyEndpointRejectsUser(t *testing.T) {
	e, keys, _ := setupTestRouter(t)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/wallet/trades/ingest", bytes.NewBufferString("{}"))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	req.Header.Set("Authorization", "Bearer "+keys.UserToken(t))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for non-admin on trades/ingest, got %d", rec.Code)
	}
}

func TestRoutes_AdminOnlyEndpointAllowsAdmin(t *testing.T) {
	e, keys, _ := setupTestRouter(t)

	tenantID := uuid.New()
	tradingAccID := uuid.New()
	closeTime := time.Now().UTC().Format(time.RFC3339)

	payload := map[string]any{
		"tenant_id":               tenantID.String(),
		"trading_account_id":      tradingAccID.String(),
		"external_transaction_id": "tx-adm-1",
		"symbol":                  "EURUSD",
		"lots":                    1.0,
		"close_time":              closeTime,
		"rebate_amount":           "50.00",
		"rebate_currency":         "USD",
	}
	body, _ := json.Marshal(payload)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/wallet/trades/ingest", bytes.NewBuffer(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	req.Header.Set("Authorization", "Bearer "+keys.AdminToken(t))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for admin on trades/ingest, got %d (body: %s)", rec.Code, rec.Body.String())
	}
}

func TestRoutes_TenantUserOwnershipEnforcement(t *testing.T) {
	e, keys, tenantUserRepo := setupTestRouter(t)

	tenantID := uuid.New()
	callerUserID := uuid.New()
	targetUserID := uuid.New()

	// Configure mock to return caller user and target user
	callerTU := &entity.TenantUser{ID: callerUserID, TenantID: tenantID, UserID: 1001, Role: entity.RoleF1}
	targetTU := &entity.TenantUser{ID: targetUserID, TenantID: tenantID, UserID: 1002, Role: entity.RoleF2}

	tenantUserRepo.FindByIDFn = func(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error) {
		if id == callerUserID {
			return callerTU, nil
		}
		if id == targetUserID {
			return targetTU, nil
		}
		return nil, nil
	}

	tok, err := keys.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID:       1001,
		TenantID:     tenantID,
		TenantUserID: callerUserID,
		Role:         "F1",
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("accessing own balance succeeds", func(t *testing.T) {
		url := "/api/v1/wallet/balances/" + tenantID.String() + "/" + callerUserID.String()
		req := httptest.NewRequest(http.MethodGet, url, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d (body: %s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("accessing another tenant user balance is forbidden", func(t *testing.T) {
		url := "/api/v1/wallet/balances/" + tenantID.String() + "/" + targetUserID.String()
		req := httptest.NewRequest(http.MethodGet, url, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden, got %d", rec.Code)
		}
	})
}

func TestRoutes_AdminMoneyActionsRequireJSON(t *testing.T) {
	e, keys, tenantUserRepo := setupTestRouter(t)
	tenantID, memberID := uuid.New(), uuid.New()
	tenantUserRepo.FindByIDFn = func(context.Context, uuid.UUID) (*entity.TenantUser, error) {
		return &entity.TenantUser{ID: memberID, TenantID: tenantID}, nil
	}
	withdrawal := "/withdrawals/" + uuid.NewString()
	account := "/accounts/" + tenantID.String() + "/" + memberID.String()
	for _, path := range []string{
		withdrawal + "/approve", withdrawal + "/reject", withdrawal + "/confirm", withdrawal + "/fail",
		account + "/freeze", account + "/unfreeze", account + "/adjust",
	} {
		for contentType, refused := range map[string]bool{
			"":                                  true,
			"text/plain":                        true,
			"text/plain; x=application/json":    true,
			"application/x-www-form-urlencoded": true,
			"multipart/form-data; boundary=x":   true,
			"application/json":                  false,
			"Application/JSON; charset=utf-8":   false,
		} {
			// An empty body must not slip past the check either.
			for _, body := range []string{"", `{"reason":"x"}`} {
				req := httptest.NewRequest(http.MethodPost, "/api/v1/wallet"+path, bytes.NewBufferString(body))
				if contentType != "" {
					req.Header.Set(echo.HeaderContentType, contentType)
				}
				req.Header.Set("Authorization", "Bearer "+keys.AdminToken(t))
				rec := httptest.NewRecorder()
				e.ServeHTTP(rec, req)
				if got := rec.Code == http.StatusUnsupportedMediaType; got != refused {
					t.Errorf("%s with %q, body %q: status %d", path, contentType, body, rec.Code)
				}
			}
		}
	}
}
