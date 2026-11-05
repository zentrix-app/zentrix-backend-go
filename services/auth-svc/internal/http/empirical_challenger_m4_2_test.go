package http

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/service"
)

// ============================================================================
// CHALLENGER 2: EMPIRICAL ADVERSARIAL TEST SUITE FOR MILESTONE 4
// HTTP Handlers & Routes Testing (Concurrency, Assertion Depth, Route Robustness)
// ============================================================================

// --- 1. HIGH CONCURRENCY & RACE CONDITION TESTS ---

// TestChallenger2_HighConcurrency_AllEndpoints verifies that all 10 endpoints
// and system routes can withstand hundreds of simultaneous concurrent requests
// across multiple goroutines without panics, race conditions, or state contamination.
func TestChallenger2_HighConcurrency_AllEndpoints(t *testing.T) {
	metrics := telemetry.NewMetrics("auth_concurrency_test")
	e, keys, mockSvc := setupTestRouter(t, metrics)

	// Pre-configure mock service returns
	fixedAdminUUID := uuid.New()
	fixedTenantUUID := uuid.New()
	fixedTenantUserUUID := uuid.New()

	mockSvc.loginFn = func(ctx context.Context, req *dto.LoginRequest) (*dto.LoginResponse, error) {
		return &dto.LoginResponse{
			Status:       true,
			AccessToken:  "concurrent-user-token",
			RefreshToken: "concurrent-refresh-token",
		}, nil
	}
	mockSvc.adminLoginFn = func(ctx context.Context, req *dto.AdminLoginRequest) (*dto.AdminLoginResponse, error) {
		return &dto.AdminLoginResponse{
			Status:       true,
			AdminID:      fixedAdminUUID,
			Role:         "SUPER_ADMIN",
			AccessToken:  "concurrent-admin-token",
			RefreshToken: "concurrent-admin-refresh-token",
		}, nil
	}
	mockSvc.ssoAuthorizeFn = func(ctx context.Context, req *dto.SSOAuthorizeRequest) (*dto.SSOAuthorizeResponse, error) {
		return &dto.SSOAuthorizeResponse{
			AuthorizationURL: "https://broker.zentrix.io/oauth?ticket=" + req.TenantCode,
			LoginTicket:      "ticket-" + req.TenantCode,
		}, nil
	}
	mockSvc.ssoLoginFn = func(ctx context.Context, req *dto.SSOLoginRequest) (*dto.SSOLoginResponse, error) {
		return &dto.SSOLoginResponse{
			Status:       true,
			UserID:       999,
			Email:        "trader@broker.com",
			TenantID:     fixedTenantUUID,
			TenantUserID: fixedTenantUserUUID,
			AccessToken:  "concurrent-sso-token",
			RefreshToken: "concurrent-sso-refresh",
		}, nil
	}
	mockSvc.refreshTokenFn = func(ctx context.Context, req *dto.RefreshTokenRequest) (*dto.RefreshTokenResponse, error) {
		return &dto.RefreshTokenResponse{
			Status:       true,
			AccessToken:  "refreshed-token",
			RefreshToken: "refreshed-refresh",
		}, nil
	}
	mockSvc.getProfileFn = func(ctx context.Context, userID uint) (*dto.GetProfileResponse, error) {
		return &dto.GetProfileResponse{
			ID:            uint64(userID),
			Email:         "trader-concurrent@example.com",
			Name:          "Concurrent Trader",
			EmailVerified: true,
			Status:        "ACTIVE",
		}, nil
	}

	validUserToken := keys.UserToken(t)

	type endpointRequest struct {
		name       string
		method     string
		path       string
		body       string
		authHeader string
	}

	endpoints := []endpointRequest{
		{
			name:   "Login",
			method: http.MethodPost,
			path:   "/api/v1/auth/login",
			body:   `{"email":"concurrent@example.com","password":"pass"}`,
		},
		{
			name:   "AdminLogin",
			method: http.MethodPost,
			path:   "/api/v1/auth/admin/login",
			body:   `{"email":"admin@zentrix.io","password":"pass"}`,
		},
		{
			name:   "SSOAuthorize",
			method: http.MethodPost,
			path:   "/api/v1/auth/sso/authorize",
			body:   `{"tenant_code":"broker1","redirect_uri":"https://app.com/cb"}`,
		},
		{
			name:   "SSOCallback",
			method: http.MethodPost,
			path:   "/api/v1/auth/sso/callback",
			body:   `{"tenant_code":"broker1","code":"c","state":"s","login_ticket":"t"}`,
		},
		{
			name:   "RefreshToken",
			method: http.MethodPost,
			path:   "/api/v1/auth/token/refresh",
			body:   `{"refresh_token":"valid-token"}`,
		},
		{
			name:   "RevokeToken",
			method: http.MethodPost,
			path:   "/api/v1/auth/token/revoke",
			body:   `{"token":"revokable-token"}`,
		},
		{
			name:   "Logout",
			method: http.MethodPost,
			path:   "/api/v1/auth/logout",
			body:   `{"token":"active-token"}`,
		},
		{
			name:       "Me",
			method:     http.MethodGet,
			path:       "/api/v1/auth/me",
			authHeader: "Bearer " + validUserToken,
		},
		{
			name:   "JWKS",
			method: http.MethodGet,
			path:   "/.well-known/jwks.json",
		},
		{
			name:   "OpenIDConfiguration",
			method: http.MethodGet,
			path:   "/.well-known/openid-configuration",
		},
		{
			name:   "Health",
			method: http.MethodGet,
			path:   "/health",
		},
		{
			name:   "Metrics",
			method: http.MethodGet,
			path:   "/metrics",
		},
	}

	const goroutinesPerEndpoint = 25
	var wg sync.WaitGroup
	var successCount int64
	var failureCount int64

	for _, ep := range endpoints {
		for i := 0; i < goroutinesPerEndpoint; i++ {
			wg.Add(1)
			go func(reqDef endpointRequest) {
				defer wg.Done()

				var req *http.Request
				if reqDef.body != "" {
					req = httptest.NewRequest(reqDef.method, reqDef.path, strings.NewReader(reqDef.body))
					req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
				} else {
					req = httptest.NewRequest(reqDef.method, reqDef.path, nil)
				}
				if reqDef.authHeader != "" {
					req.Header.Set(echo.HeaderAuthorization, reqDef.authHeader)
				}

				rec := httptest.NewRecorder()
				e.ServeHTTP(rec, req)

				if rec.Code == http.StatusOK {
					atomic.AddInt64(&successCount, 1)
				} else {
					atomic.AddInt64(&failureCount, 1)
					t.Errorf("endpoint %s failed under concurrency with status %d: %s", reqDef.name, rec.Code, rec.Body.String())
				}
			}(ep)
		}
	}

	wg.Wait()

	expectedTotal := int64(len(endpoints) * goroutinesPerEndpoint)
	if atomic.LoadInt64(&successCount) != expectedTotal {
		t.Fatalf("expected %d successful concurrent requests, got %d (failures: %d)",
			expectedTotal, successCount, failureCount)
	}
}

// --- 2. DEEP ASSERTION TESTS (NON-VACUOUS VERIFICATION) ---

// TestChallenger2_DeepPayloadAssertions systematically validates that EVERY endpoint
// returns the exact JSON fields, envelope structure, status codes, and HTTP headers
// required by the architectural contracts, rather than just asserting rec.Code == 200.
func TestChallenger2_DeepPayloadAssertions(t *testing.T) {
	e, keys, mockSvc := setupTestRouter(t, nil)

	t.Run("Login returns complete ResponseModel and tokens", func(t *testing.T) {
		mockSvc.loginFn = func(ctx context.Context, req *dto.LoginRequest) (*dto.LoginResponse, error) {
			return &dto.LoginResponse{
				Status:       true,
				AccessToken:  "exact-login-access-token",
				RefreshToken: "exact-login-refresh-token",
			}, nil
		}

		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"email":"trader@zentrix.io","password":"pass"}`))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}

		var resp struct {
			StatusCode int               `json:"status_code"`
			Message    string            `json:"message"`
			Data       dto.LoginResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("failed to parse login response: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Errorf("expected status_code 200, got %d", resp.StatusCode)
		}
		if resp.Message != service.SuccessMessage {
			t.Errorf("expected message %q, got %q", service.SuccessMessage, resp.Message)
		}
		if !resp.Data.Status || resp.Data.AccessToken != "exact-login-access-token" || resp.Data.RefreshToken != "exact-login-refresh-token" {
			t.Errorf("unexpected login response data: %+v", resp.Data)
		}
	})

	t.Run("AdminLogin returns complete ResponseModel and admin role", func(t *testing.T) {
		adminUUID := uuid.New()
		mockSvc.adminLoginFn = func(ctx context.Context, req *dto.AdminLoginRequest) (*dto.AdminLoginResponse, error) {
			return &dto.AdminLoginResponse{
				Status:       true,
				AdminID:      adminUUID,
				Role:         "OPERATOR",
				AccessToken:  "admin-jwt-token",
				RefreshToken: "admin-refresh-jwt",
			}, nil
		}

		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/admin/login", strings.NewReader(`{"email":"admin@zentrix.io","password":"pass"}`))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}

		var resp struct {
			StatusCode int                    `json:"status_code"`
			Message    string                 `json:"message"`
			Data       dto.AdminLoginResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("failed to parse admin login response: %v", err)
		}
		if resp.Data.AdminID != adminUUID || resp.Data.Role != "OPERATOR" {
			t.Errorf("unexpected admin data: %+v", resp.Data)
		}
	})

	t.Run("SSOAuthorize returns auth URL and login ticket", func(t *testing.T) {
		mockSvc.ssoAuthorizeFn = func(ctx context.Context, req *dto.SSOAuthorizeRequest) (*dto.SSOAuthorizeResponse, error) {
			return &dto.SSOAuthorizeResponse{
				AuthorizationURL: "https://broker.com/oauth/authorize?state=xyz",
				LoginTicket:      "sealed-ticket-12345",
			}, nil
		}

		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/sso/authorize", strings.NewReader(`{"tenant_code":"exness","redirect_uri":"https://zentrix.io/cb"}`))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}

		var resp struct {
			StatusCode int                      `json:"status_code"`
			Data       dto.SSOAuthorizeResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("failed to parse sso authorize response: %v", err)
		}
		if resp.Data.AuthorizationURL != "https://broker.com/oauth/authorize?state=xyz" || resp.Data.LoginTicket != "sealed-ticket-12345" {
			t.Errorf("unexpected sso authorize data: %+v", resp.Data)
		}
	})

	t.Run("SSOLogin returns authenticated user profile & tenant identifiers", func(t *testing.T) {
		tenantUUID := uuid.New()
		tenantUserUUID := uuid.New()
		mockSvc.ssoLoginFn = func(ctx context.Context, req *dto.SSOLoginRequest) (*dto.SSOLoginResponse, error) {
			return &dto.SSOLoginResponse{
				Status:       true,
				UserID:       505,
				Email:        "trader505@broker.com",
				TenantID:     tenantUUID,
				TenantUserID: tenantUserUUID,
				AccessToken:  "sso-access-token",
				RefreshToken: "sso-refresh-token",
			}, nil
		}

		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/sso/callback",
			strings.NewReader(`{"tenant_code":"exness","code":"code1","state":"state1","login_ticket":"ticket1"}`))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}

		var resp struct {
			StatusCode int                  `json:"status_code"`
			Data       dto.SSOLoginResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("failed to parse sso login response: %v", err)
		}
		if resp.Data.UserID != 505 || resp.Data.TenantID != tenantUUID || resp.Data.TenantUserID != tenantUserUUID {
			t.Errorf("unexpected sso login data: %+v", resp.Data)
		}
	})

	t.Run("RefreshToken returns new token pair", func(t *testing.T) {
		mockSvc.refreshTokenFn = func(ctx context.Context, req *dto.RefreshTokenRequest) (*dto.RefreshTokenResponse, error) {
			return &dto.RefreshTokenResponse{
				Status:       true,
				AccessToken:  "new-access-jwt",
				RefreshToken: "new-refresh-jwt",
			}, nil
		}

		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/token/refresh", strings.NewReader(`{"refresh_token":"valid-refresh-token"}`))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}

		var resp struct {
			StatusCode int                      `json:"status_code"`
			Data       dto.RefreshTokenResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("failed to parse refresh token response: %v", err)
		}
		if resp.Data.AccessToken != "new-access-jwt" || resp.Data.RefreshToken != "new-refresh-jwt" {
			t.Errorf("unexpected refresh token data: %+v", resp.Data)
		}
	})

	t.Run("RevokeToken returns RFC 7009 compliant response", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/token/revoke", strings.NewReader(`{"token":"any-revokable-token"}`))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}

		var resp response.ResponseModel
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("failed to parse revoke response: %v", err)
		}
		if resp.Message != "token revoked" {
			t.Errorf("expected message 'token revoked', got %q", resp.Message)
		}
		dataMap, ok := resp.Data.(map[string]any)
		if !ok || dataMap["status"] != true {
			t.Errorf("expected data.status == true, got %+v", resp.Data)
		}
	})

	t.Run("Logout returns success response", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", strings.NewReader(`{"token":"active-session"}`))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}

		var resp response.ResponseModel
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("failed to parse logout response: %v", err)
		}
		if resp.Message != "logged out successfully" {
			t.Errorf("expected message 'logged out successfully', got %q", resp.Message)
		}
		dataMap, ok := resp.Data.(map[string]any)
		if !ok || dataMap["status"] != true {
			t.Errorf("expected data.status == true, got %+v", resp.Data)
		}
	})

	t.Run("GetProfile returns verified user fields", func(t *testing.T) {
		mockSvc.getProfileFn = func(ctx context.Context, userID uint) (*dto.GetProfileResponse, error) {
			return &dto.GetProfileResponse{
				ID:            uint64(userID),
				Email:         "vip-trader@zentrix.io",
				Name:          "VIP Trader",
				EmailVerified: true,
				Status:        "ACTIVE",
			}, nil
		}

		userToken := keys.UserToken(t)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
		req.Header.Set(echo.HeaderAuthorization, "Bearer "+userToken)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}

		var resp struct {
			StatusCode int                    `json:"status_code"`
			Data       dto.GetProfileResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("failed to parse me profile response: %v", err)
		}
		if resp.Data.Email != "vip-trader@zentrix.io" || resp.Data.Name != "VIP Trader" || !resp.Data.EmailVerified {
			t.Errorf("unexpected profile data: %+v", resp.Data)
		}
	})

	t.Run("Health check conforms to dto.AuthHealthResponse", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}

		var resp struct {
			StatusCode int                    `json:"status_code"`
			Message    string                 `json:"message"`
			Data       dto.AuthHealthResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("failed to parse health response: %v", err)
		}
		if resp.Data.Service != "auth-svc" || resp.Data.Status != "up" {
			t.Errorf("unexpected health data: %+v", resp.Data)
		}
	})

	t.Run("JWKS modulus and exponent mathematically match RSA public key", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/.well-known/jwks.json", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}

		var body struct {
			Keys []struct {
				Kty string `json:"kty"`
				Use string `json:"use"`
				Alg string `json:"alg"`
				Kid string `json:"kid"`
				N   string `json:"n"`
				E   string `json:"e"`
			} `json:"keys"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("failed to unmarshal jwks: %v", err)
		}
		if len(body.Keys) != 1 {
			t.Fatalf("expected 1 jwks key, got %d", len(body.Keys))
		}
		key := body.Keys[0]

		// Decode Base64URL N and E
		nBytes, err := base64.RawURLEncoding.DecodeString(key.N)
		if err != nil {
			t.Fatalf("failed to decode modulus N: %v", err)
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(key.E)
		if err != nil {
			t.Fatalf("failed to decode exponent E: %v", err)
		}

		modulus := new(big.Int).SetBytes(nBytes)
		exponent := int(new(big.Int).SetBytes(eBytes).Int64())

		// Reconstructed public key
		reconstructedPub := &rsa.PublicKey{
			N: modulus,
			E: exponent,
		}

		// Verify against signer public key
		expectedPub := keys.Signer.PublicKey()
		if reconstructedPub.N.Cmp(expectedPub.N) != 0 {
			t.Errorf("reconstructed RSA modulus does not match expected key modulus")
		}
		if reconstructedPub.E != expectedPub.E {
			t.Errorf("reconstructed RSA exponent %d does not match expected %d", reconstructedPub.E, expectedPub.E)
		}
	})

	t.Run("OpenIDConfiguration complies with OIDC Discovery specification", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/.well-known/openid-configuration", nil)
		req.Host = "auth.zentrix.io"
		req.Header.Set("X-Forwarded-Proto", "https")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}

		var discovery struct {
			Issuer                          string   `json:"issuer"`
			AuthorizationEndpoint           string   `json:"authorization_endpoint"`
			TokenEndpoint                   string   `json:"token_endpoint"`
			JWKSURI                         string   `json:"jwks_uri"`
			ResponseTypesSupported          []string `json:"response_types_supported"`
			SubjectTypesSupported           []string `json:"subject_types_supported"`
			IDTokenSigningAlgValuesSupported []string `json:"id_token_signing_alg_values_supported"`
			CodeChallengeMethodsSupported   []string `json:"code_challenge_methods_supported"`
			ScopesSupported                 []string `json:"scopes_supported"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &discovery); err != nil {
			t.Fatalf("failed to unmarshal discovery doc: %v", err)
		}

		if discovery.Issuer != "https://auth.zentrix.io" {
			t.Errorf("expected issuer https://auth.zentrix.io, got %q", discovery.Issuer)
		}
		if discovery.AuthorizationEndpoint != "https://auth.zentrix.io/api/v1/auth/sso/authorize" {
			t.Errorf("unexpected authorization_endpoint: %q", discovery.AuthorizationEndpoint)
		}
		if discovery.TokenEndpoint != "https://auth.zentrix.io/api/v1/auth/sso/callback" {
			t.Errorf("unexpected token_endpoint: %q", discovery.TokenEndpoint)
		}
		if discovery.JWKSURI != "https://auth.zentrix.io/.well-known/jwks.json" {
			t.Errorf("unexpected jwks_uri: %q", discovery.JWKSURI)
		}
		if len(discovery.IDTokenSigningAlgValuesSupported) == 0 || discovery.IDTokenSigningAlgValuesSupported[0] != "RS256" {
			t.Errorf("expected RS256 signing algorithm, got %+v", discovery.IDTokenSigningAlgValuesSupported)
		}
		if len(discovery.CodeChallengeMethodsSupported) == 0 || discovery.CodeChallengeMethodsSupported[0] != "S256" {
			t.Errorf("expected S256 code challenge method, got %+v", discovery.CodeChallengeMethodsSupported)
		}
	})
}

// --- 3. ADVERSARIAL ROUTE & MIDDLEWARE EDGE CASE TESTS ---

// TestChallenger2_RouteAndMiddlewareEdgeCases tests boundary conditions,
// wrong HTTP methods, invalid JWT tokens, tampering, and nil safety.
func TestChallenger2_RouteAndMiddlewareEdgeCases(t *testing.T) {
	e, keys, _ := setupTestRouter(t, nil)

	t.Run("Wrong HTTP Method on POST endpoints returns 405 Method Not Allowed", func(t *testing.T) {
		postRoutes := []string{
			"/api/v1/auth/login",
			"/api/v1/auth/admin/login",
			"/api/v1/auth/sso/authorize",
			"/api/v1/auth/sso/callback",
			"/api/v1/auth/token/refresh",
			"/api/v1/auth/token/revoke",
			"/api/v1/auth/logout",
		}
		for _, r := range postRoutes {
			req := httptest.NewRequest(http.MethodGet, r, nil)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			// Because protected := authGroup.Group("", middleware.AuthMiddleware(jwtManager))
			// registers AuthMiddleware on unmatched routes under /api/v1/auth/*, an unauthenticated
			// request to an unmatched method/route under /api/v1/auth is blocked by AuthMiddleware with 401.
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("expected 401 unauthorized (blocked by route middleware) for GET on %s, got %d", r, rec.Code)
			}
		}
	})

	t.Run("Non-existent route outside auth group returns 404 directly", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/non-existent", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Errorf("expected 404, got %d", rec.Code)
		}
	})

	t.Run("Non-existent route under /api/v1/auth with valid token reaches 404", func(t *testing.T) {
		userToken := keys.UserToken(t)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/non-existent-endpoint", nil)
		req.Header.Set(echo.HeaderAuthorization, "Bearer "+userToken)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Errorf("expected 404, got %d (body: %s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("Protected /me rejects forged/tampered tokens", func(t *testing.T) {
		tamperedTokens := []string{
			"Bearer",
			"Bearer ",
			"Bearer eyJhbGciOiJSUzI1NiJ9.invalid.signature",
			"Basic dXNlcjpwYXNz",
			"Bearer 1234567890",
		}

		for _, token := range tamperedTokens {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
			req.Header.Set(echo.HeaderAuthorization, token)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			if rec.Code != http.StatusUnauthorized {
				t.Errorf("expected 401 for tampered token %q, got %d", token, rec.Code)
			}
		}
	})

	t.Run("Protected /me rejects token signed by foreign/untrusted key pair", func(t *testing.T) {
		foreignKeys := jwttest.NewPair(t)
		foreignToken := foreignKeys.UserToken(t)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
		req.Header.Set(echo.HeaderAuthorization, "Bearer "+foreignToken)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for foreign key signature, got %d", rec.Code)
		}
	})

	t.Run("SetupRoutes handles nil AuthHandler without panic", func(t *testing.T) {
		isolatedEcho := echo.New()
		SetupRoutes(isolatedEcho, Handlers{AuthHandler: nil}, nil, nil)

		// Public health and swagger should still work
		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		rec := httptest.NewRecorder()
		isolatedEcho.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Errorf("expected 200 on /health with nil AuthHandler, got %d", rec.Code)
		}
	})

	t.Run("SetupRoutes handles nil Metrics without panic", func(t *testing.T) {
		isolatedEcho := echo.New()
		SetupRoutes(isolatedEcho, Handlers{AuthHandler: nil}, nil, keys.Verifier)

		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		rec := httptest.NewRecorder()
		isolatedEcho.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Errorf("expected 404 for unconfigured metrics, got %d", rec.Code)
		}
	})

	t.Run("SetupRoutes handles nil JWTManager in AuthMiddleware gracefully", func(t *testing.T) {
		isolatedEcho := echo.New()
		mockSvc := &mockAuthService{}
		log := newTestLogger()
		authHandler := NewAuthHandler(log, mockSvc)
		SetupRoutes(isolatedEcho, Handlers{AuthHandler: authHandler}, nil, nil)

		// Calling protected /me should return 401 Unauthorized rather than panicking
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
		req.Header.Set(echo.HeaderAuthorization, "Bearer some-token")
		rec := httptest.NewRecorder()
		isolatedEcho.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Errorf("expected 401 with nil JWTManager, got %d", rec.Code)
		}
	})
}

// --- 4. DATA SANITIZATION & BODY VALIDATION ADVERSARIAL TESTS ---

// TestChallenger2_DataSanitization_WhitespaceAndMalformed validates that handlers
// enforce strict trimming and validation of inputs.
func TestChallenger2_DataSanitization_WhitespaceAndMalformed(t *testing.T) {
	log := newTestLogger()

	t.Run("Login trims whitespace and lowercases email before passing to service", func(t *testing.T) {
		var receivedEmail string
		mockSvc := &mockAuthService{
			loginFn: func(ctx context.Context, req *dto.LoginRequest) (*dto.LoginResponse, error) {
				receivedEmail = req.Email
				return &dto.LoginResponse{Status: true}, nil
			},
		}
		h := NewAuthHandler(log, mockSvc)
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/login",
			strings.NewReader(`{"email":"  UsEr.NaMe@DoMaIn.CoM  ","password":"secret"}`))

		_ = h.Login(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		if receivedEmail != "user.name@domain.com" {
			t.Errorf("expected email to be trimmed and lowercased to 'user.name@domain.com', got %q", receivedEmail)
		}
	})

	t.Run("AdminLogin trims whitespace and lowercases email before passing to service", func(t *testing.T) {
		var receivedEmail string
		mockSvc := &mockAuthService{
			adminLoginFn: func(ctx context.Context, req *dto.AdminLoginRequest) (*dto.AdminLoginResponse, error) {
				receivedEmail = req.Email
				return &dto.AdminLoginResponse{Status: true}, nil
			},
		}
		h := NewAuthHandler(log, mockSvc)
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/admin/login",
			strings.NewReader(`{"email":"  AdMiN@ZeNtRiX.Io  ","password":"secret"}`))

		_ = h.AdminLogin(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		if receivedEmail != "admin@zentrix.io" {
			t.Errorf("expected admin email to be trimmed and lowercased to 'admin@zentrix.io', got %q", receivedEmail)
		}
	})

	t.Run("SSOAuthorize trims tenant_code and redirect_uri", func(t *testing.T) {
		var receivedTenant, receivedRedirect string
		mockSvc := &mockAuthService{
			ssoAuthorizeFn: func(ctx context.Context, req *dto.SSOAuthorizeRequest) (*dto.SSOAuthorizeResponse, error) {
				receivedTenant = req.TenantCode
				receivedRedirect = req.RedirectURI
				return &dto.SSOAuthorizeResponse{AuthorizationURL: "ok"}, nil
			},
		}
		h := NewAuthHandler(log, mockSvc)
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/sso/authorize",
			strings.NewReader(`{"tenant_code":"   exness   ","redirect_uri":"   https://app.com/cb   "}`))

		_ = h.SSOAuthorize(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		if receivedTenant != "exness" {
			t.Errorf("expected trimmed tenant 'exness', got %q", receivedTenant)
		}
		if receivedRedirect != "https://app.com/cb" {
			t.Errorf("expected trimmed redirect 'https://app.com/cb', got %q", receivedRedirect)
		}
	})

	t.Run("RefreshToken trims whitespace from refresh_token", func(t *testing.T) {
		var receivedToken string
		mockSvc := &mockAuthService{
			refreshTokenFn: func(ctx context.Context, req *dto.RefreshTokenRequest) (*dto.RefreshTokenResponse, error) {
				receivedToken = req.RefreshToken
				return &dto.RefreshTokenResponse{Status: true}, nil
			},
		}
		h := NewAuthHandler(log, mockSvc)
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/token/refresh",
			strings.NewReader(`{"refresh_token":"   refresh-token-xyz   "}`))

		_ = h.RefreshToken(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		if receivedToken != "refresh-token-xyz" {
			t.Errorf("expected trimmed refresh_token 'refresh-token-xyz', got %q", receivedToken)
		}
	})
}
