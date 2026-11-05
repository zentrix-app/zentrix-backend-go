package http

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/service"
)

func generateTestJWTManager(t *testing.T, keyID string) *security.JWTManager {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	privDER := x509.MarshalPKCS1PrivateKey(key)
	privPEM := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: privDER}))

	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatalf("marshal public key: %v", err)
	}
	pubPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))

	mgr, err := security.NewJWTManager(security.JWTConfig{
		PrivateKeyPEM: privPEM,
		PublicKeyPEM:  pubPEM,
		KeyID:         keyID,
	})
	if err != nil {
		t.Fatalf("new jwt manager: %v", err)
	}
	return mgr
}

func TestAuthHandler_Login(t *testing.T) {
	log := newTestLogger()

	t.Run("invalid_request_body", func(t *testing.T) {
		h := NewAuthHandler(log, &mockAuthService{})
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/login", strings.NewReader("{invalid-json"))
		err := h.Login(c)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("missing_email", func(t *testing.T) {
		h := NewAuthHandler(log, &mockAuthService{})
		body := `{"password":"secret"}`
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/login", strings.NewReader(body))
		_ = h.Login(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("missing_password", func(t *testing.T) {
		h := NewAuthHandler(log, &mockAuthService{})
		body := `{"email":"admin@example.com"}`
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/login", strings.NewReader(body))
		_ = h.Login(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("whitespace_email", func(t *testing.T) {
		h := NewAuthHandler(log, &mockAuthService{})
		body := `{"email":"   ","password":"secret"}`
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/login", strings.NewReader(body))
		_ = h.Login(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("service_wrong_password", func(t *testing.T) {
		mockSvc := &mockAuthService{
			loginFn: func(ctx context.Context, req *dto.LoginRequest) (*dto.LoginResponse, error) {
				return nil, service.ErrWrongPassword
			},
		}
		h := NewAuthHandler(log, mockSvc)
		body := `{"email":"admin@example.com","password":"wrong"}`
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/login", strings.NewReader(body))
		_ = h.Login(c)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", rec.Code)
		}
	})

	t.Run("happy_path", func(t *testing.T) {
		mockSvc := &mockAuthService{
			loginFn: func(ctx context.Context, req *dto.LoginRequest) (*dto.LoginResponse, error) {
				return &dto.LoginResponse{
					Status:       true,
					AccessToken:  "valid-access-token",
					RefreshToken: "valid-refresh-token",
				}, nil
			},
		}
		h := NewAuthHandler(log, mockSvc)
		body := `{"email":"Admin@Example.com ","password":"secret"}`
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/login", strings.NewReader(body))
		_ = h.Login(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	})
}

func TestAuthHandler_AdminLogin(t *testing.T) {
	log := newTestLogger()

	t.Run("invalid_request_body", func(t *testing.T) {
		h := NewAuthHandler(log, &mockAuthService{})
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/admin/login", strings.NewReader("bad-json"))
		_ = h.AdminLogin(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("missing_email", func(t *testing.T) {
		h := NewAuthHandler(log, &mockAuthService{})
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/admin/login", strings.NewReader(`{"password":"pass"}`))
		_ = h.AdminLogin(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("missing_password", func(t *testing.T) {
		h := NewAuthHandler(log, &mockAuthService{})
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/admin/login", strings.NewReader(`{"email":"admin@zentrix.io"}`))
		_ = h.AdminLogin(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("service_account_locked", func(t *testing.T) {
		mockSvc := &mockAuthService{
			adminLoginFn: func(ctx context.Context, req *dto.AdminLoginRequest) (*dto.AdminLoginResponse, error) {
				return nil, service.ErrAccountLocked
			},
		}
		h := NewAuthHandler(log, mockSvc)
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/admin/login", strings.NewReader(`{"email":"admin@zentrix.io","password":"pass"}`))
		_ = h.AdminLogin(c)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d", rec.Code)
		}
	})

	t.Run("happy_path", func(t *testing.T) {
		adminUUID := uuid.New()
		mockSvc := &mockAuthService{
			adminLoginFn: func(ctx context.Context, req *dto.AdminLoginRequest) (*dto.AdminLoginResponse, error) {
				return &dto.AdminLoginResponse{
					Status:       true,
					AdminID:      adminUUID,
					Role:         "SUPER_ADMIN",
					AccessToken:  "admin-access",
					RefreshToken: "admin-refresh",
				}, nil
			},
		}
		h := NewAuthHandler(log, mockSvc)
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/admin/login", strings.NewReader(`{"email":"admin@zentrix.io","password":"pass"}`))
		_ = h.AdminLogin(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	})
}

func TestAuthHandler_SSOAuthorize(t *testing.T) {
	log := newTestLogger()

	t.Run("invalid_request_body", func(t *testing.T) {
		h := NewAuthHandler(log, &mockAuthService{})
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/sso/authorize", strings.NewReader("bad"))
		_ = h.SSOAuthorize(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("missing_tenant_code", func(t *testing.T) {
		h := NewAuthHandler(log, &mockAuthService{})
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/sso/authorize", strings.NewReader(`{"redirect_uri":"http://localhost/cb"}`))
		_ = h.SSOAuthorize(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("missing_redirect_uri", func(t *testing.T) {
		h := NewAuthHandler(log, &mockAuthService{})
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/sso/authorize", strings.NewReader(`{"tenant_code":"exness"}`))
		_ = h.SSOAuthorize(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("service_provider_error", func(t *testing.T) {
		mockSvc := &mockAuthService{
			ssoAuthorizeFn: func(ctx context.Context, req *dto.SSOAuthorizeRequest) (*dto.SSOAuthorizeResponse, error) {
				return nil, service.ErrSSOProviderError
			},
		}
		h := NewAuthHandler(log, mockSvc)
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/sso/authorize", strings.NewReader(`{"tenant_code":"exness","redirect_uri":"http://localhost/cb"}`))
		_ = h.SSOAuthorize(c)
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("expected 502, got %d", rec.Code)
		}
	})

	t.Run("happy_path", func(t *testing.T) {
		mockSvc := &mockAuthService{
			ssoAuthorizeFn: func(ctx context.Context, req *dto.SSOAuthorizeRequest) (*dto.SSOAuthorizeResponse, error) {
				return &dto.SSOAuthorizeResponse{
					AuthorizationURL: "https://broker.com/auth",
					LoginTicket:      "ticket-123",
				}, nil
			},
		}
		h := NewAuthHandler(log, mockSvc)
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/sso/authorize", strings.NewReader(`{"tenant_code":"exness","redirect_uri":"http://localhost/cb"}`))
		_ = h.SSOAuthorize(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	})
}

func TestAuthHandler_SSOLogin(t *testing.T) {
	log := newTestLogger()

	t.Run("invalid_request_body", func(t *testing.T) {
		h := NewAuthHandler(log, &mockAuthService{})
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/sso/callback", strings.NewReader("bad"))
		_ = h.SSOLogin(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("missing_fields", func(t *testing.T) {
		h := NewAuthHandler(log, &mockAuthService{})
		payloads := []string{
			`{"code":"c","state":"s","login_ticket":"t"}`,
			`{"tenant_code":"exness","state":"s","login_ticket":"t"}`,
			`{"tenant_code":"exness","code":"c","login_ticket":"t"}`,
			`{"tenant_code":"exness","code":"c","state":"s"}`,
		}
		for _, p := range payloads {
			c, rec := newTestContext(http.MethodPost, "/api/v1/auth/sso/callback", strings.NewReader(p))
			_ = h.SSOLogin(c)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 for payload %s, got %d", p, rec.Code)
			}
		}
	})

	t.Run("service_sso_conflict", func(t *testing.T) {
		mockSvc := &mockAuthService{
			ssoLoginFn: func(ctx context.Context, req *dto.SSOLoginRequest) (*dto.SSOLoginResponse, error) {
				return nil, service.ErrSSOConflict
			},
		}
		h := NewAuthHandler(log, mockSvc)
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/sso/callback", strings.NewReader(`{"tenant_code":"exness","code":"c","state":"s","login_ticket":"t"}`))
		_ = h.SSOLogin(c)
		if rec.Code != http.StatusConflict {
			t.Fatalf("expected 409, got %d", rec.Code)
		}
	})

	t.Run("happy_path", func(t *testing.T) {
		mockSvc := &mockAuthService{
			ssoLoginFn: func(ctx context.Context, req *dto.SSOLoginRequest) (*dto.SSOLoginResponse, error) {
				return &dto.SSOLoginResponse{
					Status:       true,
					UserID:       202,
					Email:        "trader@exness.com",
					TenantID:     uuid.New(),
					TenantUserID: uuid.New(),
					AccessToken:  "access",
					RefreshToken: "refresh",
				}, nil
			},
		}
		h := NewAuthHandler(log, mockSvc)
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/sso/callback", strings.NewReader(`{"tenant_code":"exness","code":"c","state":"s","login_ticket":"t"}`))
		_ = h.SSOLogin(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	})
}

func TestAuthHandler_RefreshToken(t *testing.T) {
	log := newTestLogger()

	t.Run("invalid_request_body", func(t *testing.T) {
		h := NewAuthHandler(log, &mockAuthService{})
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/token/refresh", strings.NewReader("bad"))
		_ = h.RefreshToken(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("missing_refresh_token", func(t *testing.T) {
		h := NewAuthHandler(log, &mockAuthService{})
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/token/refresh", strings.NewReader(`{"refresh_token":"   "}`))
		_ = h.RefreshToken(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("service_unauthorized", func(t *testing.T) {
		mockSvc := &mockAuthService{
			refreshTokenFn: func(ctx context.Context, req *dto.RefreshTokenRequest) (*dto.RefreshTokenResponse, error) {
				return nil, service.ErrUnauthorized
			},
		}
		h := NewAuthHandler(log, mockSvc)
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/token/refresh", strings.NewReader(`{"refresh_token":"tok"}`))
		_ = h.RefreshToken(c)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", rec.Code)
		}
	})

	t.Run("happy_path", func(t *testing.T) {
		mockSvc := &mockAuthService{
			refreshTokenFn: func(ctx context.Context, req *dto.RefreshTokenRequest) (*dto.RefreshTokenResponse, error) {
				return &dto.RefreshTokenResponse{
					Status:       true,
					AccessToken:  "new-a",
					RefreshToken: "new-r",
				}, nil
			},
		}
		h := NewAuthHandler(log, mockSvc)
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/token/refresh", strings.NewReader(`{"refresh_token":"tok"}`))
		_ = h.RefreshToken(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	})
}

func TestAuthHandler_GetProfile(t *testing.T) {
	log := newTestLogger()

	t.Run("missing_user_in_context", func(t *testing.T) {
		h := NewAuthHandler(log, &mockAuthService{})
		c, rec := newTestContext(http.MethodGet, "/api/v1/auth/me", nil)
		_ = h.GetProfile(c)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", rec.Code)
		}
	})

	t.Run("zero_user_id", func(t *testing.T) {
		h := NewAuthHandler(log, &mockAuthService{})
		c, rec := newTestContext(http.MethodGet, "/api/v1/auth/me", nil)
		c.Set(middleware.LocalsUserID, uint(0))
		_ = h.GetProfile(c)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", rec.Code)
		}
	})

	t.Run("user_id_from_middleware_context", func(t *testing.T) {
		mockSvc := &mockAuthService{
			getProfileFn: func(ctx context.Context, userID uint) (*dto.GetProfileResponse, error) {
				return &dto.GetProfileResponse{
					ID:    uint64(userID),
					Email: "user@test.com",
				}, nil
			},
		}
		h := NewAuthHandler(log, mockSvc)
		c, rec := newTestContext(http.MethodGet, "/api/v1/auth/me", nil)
		c.SetRequest(c.Request().WithContext(middleware.WithUserID(c.Request().Context(), 105)))
		_ = h.GetProfile(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	})

	t.Run("user_id_from_locals_key", func(t *testing.T) {
		mockSvc := &mockAuthService{
			getProfileFn: func(ctx context.Context, userID uint) (*dto.GetProfileResponse, error) {
				return &dto.GetProfileResponse{
					ID:    uint64(userID),
					Email: "locals@test.com",
				}, nil
			},
		}
		h := NewAuthHandler(log, mockSvc)
		c, rec := newTestContext(http.MethodGet, "/api/v1/auth/me", nil)
		c.Set(middleware.LocalsUserID, uint(106))
		_ = h.GetProfile(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	})

	t.Run("user_id_from_string_userid_key", func(t *testing.T) {
		mockSvc := &mockAuthService{
			getProfileFn: func(ctx context.Context, userID uint) (*dto.GetProfileResponse, error) {
				return &dto.GetProfileResponse{
					ID:    uint64(userID),
					Email: "stringkey@test.com",
				}, nil
			},
		}
		h := NewAuthHandler(log, mockSvc)
		c, rec := newTestContext(http.MethodGet, "/api/v1/auth/me", nil)
		c.Set("userID", uint(107))
		_ = h.GetProfile(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	})

	t.Run("service_db_error", func(t *testing.T) {
		mockSvc := &mockAuthService{
			getProfileFn: func(ctx context.Context, userID uint) (*dto.GetProfileResponse, error) {
				return nil, service.ErrDBError
			},
		}
		h := NewAuthHandler(log, mockSvc)
		c, rec := newTestContext(http.MethodGet, "/api/v1/auth/me", nil)
		c.Set("userID", uint(108))
		_ = h.GetProfile(c)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500, got %d", rec.Code)
		}
	})
}

func TestAuthHandler_RevokeToken(t *testing.T) {
	log := newTestLogger()
	h := NewAuthHandler(log, &mockAuthService{})

	t.Run("invalid_request_body", func(t *testing.T) {
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/token/revoke", strings.NewReader("bad"))
		_ = h.RevokeToken(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("empty_token", func(t *testing.T) {
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/token/revoke", strings.NewReader(`{"token":"   "}`))
		_ = h.RevokeToken(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("happy_path", func(t *testing.T) {
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/token/revoke", strings.NewReader(`{"token":"some-token","token_type_hint":"refresh_token"}`))
		_ = h.RevokeToken(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	})
}

func TestAuthHandler_Logout(t *testing.T) {
	log := newTestLogger()
	h := NewAuthHandler(log, &mockAuthService{})

	t.Run("empty_body", func(t *testing.T) {
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/logout", strings.NewReader("{}"))
		_ = h.Logout(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	})

	t.Run("with_token_in_body", func(t *testing.T) {
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/logout", strings.NewReader(`{"token":"active-token"}`))
		_ = h.Logout(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	})
}

func TestAuthHandler_JWKS(t *testing.T) {
	log := newTestLogger()

	t.Run("unconfigured_jwt_manager", func(t *testing.T) {
		h := NewAuthHandler(log, &mockAuthService{})
		c, rec := newTestContext(http.MethodGet, "/.well-known/jwks.json", nil)
		_ = h.JWKS(c)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500, got %d", rec.Code)
		}
	})

	t.Run("configured_jwt_manager_with_keyid", func(t *testing.T) {
		jwtMgr := generateTestJWTManager(t, "custom-key-id")
		h := NewAuthHandler(log, &mockAuthService{}).WithJWTManager(jwtMgr)
		c, rec := newTestContext(http.MethodGet, "/.well-known/jwks.json", nil)
		_ = h.JWKS(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}

		var body map[string][]map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("failed to parse json response: %v", err)
		}
		keys := body["keys"]
		if len(keys) != 1 {
			t.Fatalf("expected 1 key, got %d", len(keys))
		}
		k := keys[0]
		if k["kty"] != "RSA" || k["use"] != "sig" || k["alg"] != "RS256" || k["kid"] != "custom-key-id" {
			t.Fatalf("unexpected key attributes: %+v", k)
		}
		if k["n"] == "" || k["e"] == "" {
			t.Fatalf("missing modulus or exponent in key: %+v", k)
		}
	})

	t.Run("configured_jwt_manager_default_keyid", func(t *testing.T) {
		jwtMgr := generateTestJWTManager(t, "")
		h := NewAuthHandler(log, &mockAuthService{}).WithJWTManager(jwtMgr)
		c, rec := newTestContext(http.MethodGet, "/.well-known/jwks.json", nil)
		_ = h.JWKS(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}

		var body map[string][]map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if body["keys"][0]["kid"] != security.DefaultKeyID {
			t.Fatalf("expected default key ID %q, got %q", security.DefaultKeyID, body["keys"][0]["kid"])
		}
	})
}

func TestAuthHandler_OpenIDConfiguration(t *testing.T) {
	log := newTestLogger()
	h := NewAuthHandler(log, &mockAuthService{})

	t.Run("http_scheme", func(t *testing.T) {
		c, rec := newTestContext(http.MethodGet, "/.well-known/openid-configuration", nil)
		c.Request().Host = "auth.example.com"
		_ = h.OpenIDConfiguration(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}

		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if body["issuer"] != "http://auth.example.com" {
			t.Fatalf("expected issuer http://auth.example.com, got %v", body["issuer"])
		}
		if body["authorization_endpoint"] != "http://auth.example.com/api/v1/auth/sso/authorize" {
			t.Fatalf("unexpected authorization_endpoint: %v", body["authorization_endpoint"])
		}
		if body["token_endpoint"] != "http://auth.example.com/api/v1/auth/sso/callback" {
			t.Fatalf("unexpected token_endpoint: %v", body["token_endpoint"])
		}
		if body["jwks_uri"] != "http://auth.example.com/.well-known/jwks.json" {
			t.Fatalf("unexpected jwks_uri: %v", body["jwks_uri"])
		}
	})

	t.Run("https_scheme_forwarded", func(t *testing.T) {
		c, rec := newTestContext(http.MethodGet, "/.well-known/openid-configuration", nil)
		c.Request().Host = "auth.zentrix.io"
		c.Request().Header.Set("X-Forwarded-Proto", "https")
		_ = h.OpenIDConfiguration(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}

		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if body["issuer"] != "https://auth.zentrix.io" {
			t.Fatalf("expected https issuer, got %v", body["issuer"])
		}
	})

	t.Run("empty_host_defaults_localhost", func(t *testing.T) {
		c, rec := newTestContext(http.MethodGet, "/.well-known/openid-configuration", nil)
		c.Request().Host = ""
		_ = h.OpenIDConfiguration(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}

		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if body["issuer"] != "http://localhost" {
			t.Fatalf("expected http://localhost, got %v", body["issuer"])
		}
	})
}

func TestMapAuthError_Exhaustive(t *testing.T) {
	testCases := []struct {
		err          error
		expectedCode int
	}{
		// 401 Unauthorized
		{service.ErrWrongPassword, http.StatusUnauthorized},
		{service.ErrUserNotFound, http.StatusUnauthorized},
		{service.ErrUnauthorized, http.StatusUnauthorized},
		{service.ErrSSOFailed, http.StatusUnauthorized},

		// 403 Forbidden
		{service.ErrUserNotActivated, http.StatusForbidden},
		{service.ErrAccountLocked, http.StatusForbidden},
		{service.ErrSSOEmailRequired, http.StatusForbidden},
		{service.ErrSSOEmailNotVerified, http.StatusForbidden},

		// 409 Conflict
		{service.ErrSSOConflict, http.StatusConflict},

		// 502 Bad Gateway
		{service.ErrSSOProviderError, http.StatusBadGateway},

		// 500 Internal Server Error
		{service.ErrDBError, http.StatusInternalServerError},
		{service.ErrInternal, http.StatusInternalServerError},

		// 400 Bad Request (default)
		{errors.New("generic application error"), http.StatusBadRequest},
		{service.ErrSSORedirectNotAllowed, http.StatusBadRequest},
	}

	for _, tc := range testCases {
		t.Run(tc.err.Error(), func(t *testing.T) {
			c, rec := newTestContext(http.MethodGet, "/dummy", nil)
			err := mapAuthError(c, tc.err)
			if err != nil {
				t.Fatalf("unexpected error returned by handler: %v", err)
			}
			if rec.Code != tc.expectedCode {
				t.Fatalf("for err %v: expected status %d, got %d", tc.err, tc.expectedCode, rec.Code)
			}
		})
	}
}
