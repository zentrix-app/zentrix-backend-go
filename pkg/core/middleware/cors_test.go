package middleware

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
)

func TestCORS_PreflightAllowedOrigins(t *testing.T) {
	tests := []struct {
		name           string
		origin         string
		expectedStatus int
		expectAllow    bool
	}{
		{
			name:           "Production custom domain app.zentrix.cash",
			origin:         "https://app.zentrix.cash",
			expectedStatus: http.StatusNoContent,
			expectAllow:    true,
		},
		{
			name:           "Staging custom domain staging-app.zentrix.cash",
			origin:         "https://staging-app.zentrix.cash",
			expectedStatus: http.StatusNoContent,
			expectAllow:    true,
		},
		{
			name:           "Root domain zentrix.cash",
			origin:         "https://zentrix.cash",
			expectedStatus: http.StatusNoContent,
			expectAllow:    true,
		},
		{
			name:           "Arbitrary subdomain admin.zentrix.cash",
			origin:         "https://admin.zentrix.cash",
			expectedStatus: http.StatusNoContent,
			expectAllow:    true,
		},
		{
			name:           "Cloudflare Pages preview domain",
			origin:         "https://feat-branch-123.pages.dev",
			expectedStatus: http.StatusNoContent,
			expectAllow:    true,
		},
		{
			name:           "Cloudflare Workers preview domain",
			origin:         "https://preview-worker.workers.dev",
			expectedStatus: http.StatusNoContent,
			expectAllow:    true,
		},
		{
			name:           "Local development frontend localhost:3000",
			origin:         "http://localhost:3000",
			expectedStatus: http.StatusNoContent,
			expectAllow:    true,
		},
		{
			name:           "Local development on arbitrary port 5173",
			origin:         "http://localhost:5173",
			expectedStatus: http.StatusNoContent,
			expectAllow:    true,
		},
		{
			name:           "Local development 127.0.0.1:8080",
			origin:         "http://127.0.0.1:8080",
			expectedStatus: http.StatusNoContent,
			expectAllow:    true,
		},
		{
			name:           "Unauthorized malicious origin",
			origin:         "https://attacker.com",
			expectedStatus: http.StatusNoContent,
			expectAllow:    false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := echo.New()
			e.Use(CORS())
			e.POST("/api/v1/test", func(c echo.Context) error {
				return c.String(http.StatusOK, "ok")
			})

			req := httptest.NewRequest(http.MethodOptions, "/api/v1/test", nil)
			req.Header.Set(echo.HeaderOrigin, tc.origin)
			req.Header.Set(echo.HeaderAccessControlRequestMethod, http.MethodPost)
			req.Header.Set(echo.HeaderAccessControlRequestHeaders, "Authorization,Content-Type,X-Request-ID,X-Tenant-ID")
			rec := httptest.NewRecorder()

			e.ServeHTTP(rec, req)

			assert.Equal(t, tc.expectedStatus, rec.Code)
			if tc.expectAllow {
				assert.Equal(t, tc.origin, rec.Header().Get(echo.HeaderAccessControlAllowOrigin))
				assert.Equal(t, "true", rec.Header().Get(echo.HeaderAccessControlAllowCredentials))
				assert.Contains(t, rec.Header().Get(echo.HeaderAccessControlAllowMethods), http.MethodPost)
				assert.Contains(t, rec.Header().Get(echo.HeaderAccessControlAllowHeaders), "Authorization")
				assert.Contains(t, rec.Header().Get(echo.HeaderAccessControlAllowHeaders), "X-Tenant-ID")
			} else {
				assert.Empty(t, rec.Header().Get(echo.HeaderAccessControlAllowOrigin))
			}
		})
	}
}

func TestCORS_ActualRequestWithAllowedOrigin(t *testing.T) {
	e := echo.New()
	e.Use(CORS())
	e.GET("/api/v1/data", func(c echo.Context) error {
		return c.JSON(http.StatusOK, map[string]string{"result": "success"})
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/data", nil)
	req.Header.Set(echo.HeaderOrigin, "https://app.zentrix.cash")
	rec := httptest.NewRecorder()

	e.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "https://app.zentrix.cash", rec.Header().Get(echo.HeaderAccessControlAllowOrigin))
	assert.Equal(t, "true", rec.Header().Get(echo.HeaderAccessControlAllowCredentials))
}

func TestCORS_CustomEnvironmentOrigin(t *testing.T) {
	_ = os.Setenv("CORS_ALLOWED_ORIGINS", "https://custom-partner.com,https://other.io")
	defer func() {
		_ = os.Unsetenv("CORS_ALLOWED_ORIGINS")
	}()

	e := echo.New()
	e.Use(CORS())
	e.GET("/api/v1/ping", func(c echo.Context) error {
		return c.String(http.StatusOK, "pong")
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	req.Header.Set(echo.HeaderOrigin, "https://custom-partner.com")
	rec := httptest.NewRecorder()

	e.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "https://custom-partner.com", rec.Header().Get(echo.HeaderAccessControlAllowOrigin))
}
