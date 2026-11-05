package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
)

func setupTestRouter(t *testing.T, metrics *telemetry.Metrics) (*echo.Echo, *jwttest.Pair, *mockAuthService) {
	t.Helper()
	e := echo.New()
	keys := jwttest.NewPair(t)
	mockSvc := &mockAuthService{}
	log := newTestLogger()
	authHandler := NewAuthHandler(log, mockSvc).WithJWTManager(keys.Signer)
	handlers := Handlers{AuthHandler: authHandler}

	SetupRoutes(e, handlers, metrics, keys.Verifier)
	return e, keys, mockSvc
}

func TestSwaggerRoutes(t *testing.T) {
	e := echo.New()
	SetupRoutes(e, Handlers{}, nil, nil)

	t.Run("redirects /swagger to /swagger/index.html", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/swagger", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusMovedPermanently {
			t.Fatalf("expected status 301, got %d", rec.Code)
		}
		location := rec.Header().Get("Location")
		if location != "/swagger/index.html" {
			t.Fatalf("expected redirect to /swagger/index.html, got %q", location)
		}
	})

	t.Run("serves /swagger/index.html", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/swagger/index.html", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected status 200, got %d", rec.Code)
		}
	})

	t.Run("serves /swagger/doc.json", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/swagger/doc.json", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected status 200, got %d", rec.Code)
		}
	})
}

func TestRoutes_SetupRoutesWiresJWTManagerWhenNil(t *testing.T) {
	e := echo.New()
	keys := jwttest.NewPair(t)
	log := newTestLogger()
	authHandler := NewAuthHandler(log, &mockAuthService{})
	if authHandler.jwtManager != nil {
		t.Fatalf("expected nil jwtManager before SetupRoutes")
	}
	SetupRoutes(e, Handlers{AuthHandler: authHandler}, nil, keys.Verifier)
	if authHandler.jwtManager != keys.Verifier {
		t.Fatalf("expected jwtManager to be wired by SetupRoutes")
	}
}

func TestRoutes_HealthChecks(t *testing.T) {
	e, _, _ := setupTestRouter(t, nil)

	t.Run("GET /health returns 200 and up status", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected status 200, got %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"service":"auth-svc"`) {
			t.Fatalf("response missing service name: %s", rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"status":"up"`) {
			t.Fatalf("response missing status: %s", rec.Body.String())
		}
	})

	t.Run("GET /api/v1/health returns 200", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected status 200, got %d", rec.Code)
		}
	})
}

func TestRoutes_Metrics(t *testing.T) {
	t.Run("when metrics is nil, /metrics returns 404", func(t *testing.T) {
		e, _, _ := setupTestRouter(t, nil)
		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for unconfigured metrics, got %d", rec.Code)
		}

		reqApi := httptest.NewRequest(http.MethodGet, "/api/v1/metrics", nil)
		recApi := httptest.NewRecorder()
		e.ServeHTTP(recApi, reqApi)

		if recApi.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for unconfigured /api/v1/metrics, got %d", recApi.Code)
		}
	})

	t.Run("when metrics is provided, /metrics and /api/v1/metrics return 200", func(t *testing.T) {
		metrics := telemetry.NewMetrics("auth_svc_test")
		e, _, _ := setupTestRouter(t, metrics)

		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for /metrics, got %d", rec.Code)
		}

		reqApi := httptest.NewRequest(http.MethodGet, "/api/v1/metrics", nil)
		recApi := httptest.NewRecorder()
		e.ServeHTTP(recApi, reqApi)

		if recApi.Code != http.StatusOK {
			t.Fatalf("expected 200 for /api/v1/metrics, got %d", recApi.Code)
		}
	})
}

func TestRoutes_PublicAuthEndpointsRouting(t *testing.T) {
	e, _, _ := setupTestRouter(t, nil)

	cases := []struct {
		name       string
		method     string
		path       string
		body       string
		expectCode int
	}{
		{
			name:       "POST /api/v1/auth/login route reaches handler",
			method:     http.MethodPost,
			path:       "/api/v1/auth/login",
			body:       `{"email":"admin@example.com","password":"secret"}`,
			expectCode: http.StatusOK,
		},
		{
			name:       "POST /api/v1/auth/admin/login route reaches handler",
			method:     http.MethodPost,
			path:       "/api/v1/auth/admin/login",
			body:       `{"email":"admin@example.com","password":"secret"}`,
			expectCode: http.StatusOK,
		},
		{
			name:       "POST /api/v1/auth/sso/authorize route reaches handler",
			method:     http.MethodPost,
			path:       "/api/v1/auth/sso/authorize",
			body:       `{"tenant_code":"exness","redirect_uri":"https://app.com/cb"}`,
			expectCode: http.StatusOK,
		},
		{
			name:       "POST /api/v1/auth/sso/callback route reaches handler",
			method:     http.MethodPost,
			path:       "/api/v1/auth/sso/callback",
			body:       `{"tenant_code":"exness","code":"c","state":"s","login_ticket":"t"}`,
			expectCode: http.StatusOK,
		},
		{
			name:       "POST /api/v1/auth/token/refresh route reaches handler",
			method:     http.MethodPost,
			path:       "/api/v1/auth/token/refresh",
			body:       `{"refresh_token":"valid-refresh-token"}`,
			expectCode: http.StatusOK,
		},
		{
			name:       "POST /api/v1/auth/token/revoke route reaches handler",
			method:     http.MethodPost,
			path:       "/api/v1/auth/token/revoke",
			body:       `{"token":"revokable-token"}`,
			expectCode: http.StatusOK,
		},
		{
			name:       "POST /api/v1/auth/logout route reaches handler",
			method:     http.MethodPost,
			path:       "/api/v1/auth/logout",
			body:       `{}`,
			expectCode: http.StatusOK,
		},
		{
			name:       "GET /.well-known/jwks.json route reaches handler",
			method:     http.MethodGet,
			path:       "/.well-known/jwks.json",
			body:       "",
			expectCode: http.StatusOK,
		},
		{
			name:       "GET /api/v1/auth/jwks route reaches handler",
			method:     http.MethodGet,
			path:       "/api/v1/auth/jwks",
			body:       "",
			expectCode: http.StatusOK,
		},
		{
			name:       "GET /.well-known/openid-configuration route reaches handler",
			method:     http.MethodGet,
			path:       "/.well-known/openid-configuration",
			body:       "",
			expectCode: http.StatusOK,
		},
		{
			name:       "GET /api/v1/auth/.well-known/openid-configuration route reaches handler",
			method:     http.MethodGet,
			path:       "/api/v1/auth/.well-known/openid-configuration",
			body:       "",
			expectCode: http.StatusOK,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var req *http.Request
			if tc.body != "" {
				req = httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
				req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			} else {
				req = httptest.NewRequest(tc.method, tc.path, nil)
			}
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			if rec.Code != tc.expectCode {
				t.Fatalf("expected status %d for %s %s, got %d (body: %s)", tc.expectCode, tc.method, tc.path, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestRoutes_ProtectedMeEndpoint(t *testing.T) {
	e, keys, mockSvc := setupTestRouter(t, nil)

	mockSvc.getProfileFn = func(ctx context.Context, userID uint) (*dto.GetProfileResponse, error) {
		return &dto.GetProfileResponse{
			ID:            uint64(userID),
			Email:         "verified@trader.io",
			Name:          "Verified Trader",
			EmailVerified: true,
			Status:        "ACTIVE",
		}, nil
	}

	t.Run("missing authorization header returns 401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", rec.Code)
		}
	})

	t.Run("malformed bearer token returns 401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
		req.Header.Set("Authorization", "Bearer invalid-garbage-token")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", rec.Code)
		}
	})

	t.Run("valid user token returns 200 and profile", func(t *testing.T) {
		token := keys.UserToken(t)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d (body: %s)", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "verified@trader.io") {
			t.Fatalf("expected profile email in response: %s", rec.Body.String())
		}
	})
}
