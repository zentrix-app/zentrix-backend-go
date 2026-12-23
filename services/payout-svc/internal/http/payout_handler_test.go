package http

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/repository"
	"go.uber.org/zap"
)

type stubService struct {
	payouts map[uuid.UUID]*entity.TrackedPayout
	err     error
}

func (s *stubService) ProcessWithdrawalRequest(context.Context, *entity.WithdrawalRequestEvent) error {
	return nil
}
func (s *stubService) CheckPendingConfirmations(context.Context) {}
func (s *stubService) CountActive(context.Context) (int, error)  { return len(s.payouts), s.err }
func (s *stubService) GetHotWalletBalance(context.Context) (map[string]interface{}, error) {
	return map[string]interface{}{"token_usdt": "50000"}, s.err
}
func (s *stubService) CheckPayment(context.Context, uuid.UUID, string) (contracts.ChainCheck, error) {
	return contracts.ChainCheck{}, nil
}

func (s *stubService) CheckRefund(context.Context, uuid.UUID) (contracts.ChainCheck, error) {
	return contracts.ChainCheck{}, nil
}

func (s *stubService) GetPayoutStatus(_ context.Context, id uuid.UUID) (*entity.TrackedPayout, error) {
	if s.err != nil {
		return nil, s.err
	}
	if p, ok := s.payouts[id]; ok {
		return p, nil
	}
	return nil, repository.ErrPayoutNotFound
}

func setup(t *testing.T) (*echo.Echo, *stubService, *jwttest.Pair) {
	t.Helper()
	return setupAs(t, &adminaccess.Access{Role: adminaccess.RoleSuperAdmin})
}

// setupAs serves admin tokens with the given live access.
func setupAs(t *testing.T, access *adminaccess.Access) (*echo.Echo, *stubService, *jwttest.Pair) {
	t.Helper()
	e := echo.New()
	keys := jwttest.NewPair(t)
	svc := &stubService{payouts: map[uuid.UUID]*entity.TrackedPayout{}}
	SetupRoutes(e, svc, "mock", logger.NewZapLogger(zap.NewNop()), keys.Verifier,
		func(next echo.HandlerFunc) echo.HandlerFunc {
			return func(c echo.Context) error {
				if caller, ok := middleware.GetCaller(c.Request().Context()); ok && caller.IsAdmin {
					adminaccess.Set(c, access)
				}
				return next(c)
			}
		})
	return e, svc, keys
}

func call(e *echo.Echo, method, path, token string) int {
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec.Code
}

func userToken(t *testing.T, keys *jwttest.Pair, tenantID, tenantUserID uuid.UUID) string {
	t.Helper()
	tok, err := keys.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID: 1, TenantID: tenantID, TenantUserID: tenantUserID, Role: "F1",
	})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestHealth(t *testing.T) {
	e, svc, _ := setup(t)
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	var body struct {
		Data entity.PayoutHealthResponse `json:"data"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Data.Status != "UP" {
		t.Fatalf("health = %d %s", rec.Code, rec.Body.String())
	}

	svc.err = errors.New("db down")
	if code := call(e, http.MethodGet, "/health", ""); code != http.StatusServiceUnavailable {
		t.Fatalf("health with db down = %d, want 503", code)
	}
}

func TestHotWalletBalanceIsAdminOnly(t *testing.T) {
	e, _, keys := setup(t)
	path := "/api/v1/payouts/hot-wallet/balance"
	for name, tc := range map[string]struct {
		token string
		want  int
	}{
		"anonymous": {"", http.StatusUnauthorized},
		"user":      {keys.UserToken(t), http.StatusForbidden},
		"admin":     {keys.AdminToken(t), http.StatusOK},
	} {
		if code := call(e, http.MethodGet, path, tc.token); code != tc.want {
			t.Errorf("%s: got %d, want %d", name, code, tc.want)
		}
	}
}

func TestPayoutStatusOwnership(t *testing.T) {
	e, svc, keys := setup(t)
	tenant, owner := uuid.New(), uuid.New()
	id := uuid.New()
	svc.payouts[id] = &entity.TrackedPayout{WithdrawalID: id, TenantID: tenant, TenantUserID: owner}
	path := "/api/v1/payouts/" + id.String()

	for name, tc := range map[string]struct {
		path  string
		token string
		want  int
	}{
		"owner":              {path, userToken(t, keys, tenant, owner), http.StatusOK},
		"admin":              {path, keys.AdminToken(t), http.StatusOK},
		"same tenant, other": {path, userToken(t, keys, tenant, uuid.New()), http.StatusNotFound},
		"other tenant":       {path, userToken(t, keys, uuid.New(), owner), http.StatusNotFound},
		"missing payout":     {"/api/v1/payouts/" + uuid.NewString(), keys.AdminToken(t), http.StatusNotFound},
		"bad id":             {"/api/v1/payouts/nope", keys.AdminToken(t), http.StatusBadRequest},
		"anonymous":          {path, "", http.StatusUnauthorized},
	} {
		if code := call(e, http.MethodGet, tc.path, tc.token); code != tc.want {
			t.Errorf("%s: got %d, want %d", name, code, tc.want)
		}
	}

	svc.err = errors.New("db down")
	if code := call(e, http.MethodGet, path, keys.AdminToken(t)); code != http.StatusInternalServerError {
		t.Errorf("db error: got %d, want 500", code)
	}
}

func TestRetryRouteRemoved(t *testing.T) {
	e, _, keys := setup(t)
	code := call(e, http.MethodPost, "/api/v1/payouts/"+uuid.NewString()+"/retry", keys.AdminToken(t))
	if code != http.StatusNotFound && code != http.StatusMethodNotAllowed {
		t.Fatalf("retry route still served: %d", code)
	}
}

func TestOperatorIsLimitedToItsTenants(t *testing.T) {
	own, other := uuid.New(), uuid.New()
	e, svc, keys := setupAs(t, &adminaccess.Access{Role: "OPERATOR", TenantIDs: []uuid.UUID{own}})
	ownID, otherID := uuid.New(), uuid.New()
	svc.payouts[ownID] = &entity.TrackedPayout{WithdrawalID: ownID, TenantID: own}
	svc.payouts[otherID] = &entity.TrackedPayout{WithdrawalID: otherID, TenantID: other}

	for path, want := range map[string]int{
		"/api/v1/payouts/" + ownID.String():   http.StatusOK,
		"/api/v1/payouts/" + otherID.String(): http.StatusForbidden,
		"/api/v1/payouts/hot-wallet/balance":  http.StatusForbidden,
	} {
		if code := call(e, http.MethodGet, path, keys.AdminToken(t)); code != want {
			t.Errorf("%s: got %d, want %d", path, code, want)
		}
	}
}
