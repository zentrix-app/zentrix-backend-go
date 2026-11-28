package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
)

func TestCORS_PreflightAllowedOrigins(t *testing.T) {
	allowed := []string{
		"https://app.zentrix.cash",
		"https://trade.zentrix.cash/", // test trailing slash normalization
		"http://localhost:3000",
		"http://127.0.0.1:3000",
	}

	tests := []struct {
		name           string
		origin         string
		expectedStatus int
		expectAllow    bool
	}{
		{
			name:           "Configured origin https://app.zentrix.cash",
			origin:         "https://app.zentrix.cash",
			expectedStatus: http.StatusNoContent,
			expectAllow:    true,
		},
		{
			name:           "Configured origin normalized trade.zentrix.cash",
			origin:         "https://trade.zentrix.cash",
			expectedStatus: http.StatusNoContent,
			expectAllow:    true,
		},
		{
			name:           "Configured local frontend localhost:3000",
			origin:         "http://localhost:3000",
			expectedStatus: http.StatusNoContent,
			expectAllow:    true,
		},
		{
			name:           "Configured local 127.0.0.1:3000",
			origin:         "http://127.0.0.1:3000",
			expectedStatus: http.StatusNoContent,
			expectAllow:    true,
		},
		{
			name:           "Unconfigured port localhost:3001 is rejected",
			origin:         "http://localhost:3001",
			expectedStatus: http.StatusNoContent,
			expectAllow:    false,
		},
		{
			name:           "Unconfigured subdomain staging-app.zentrix.cash is rejected",
			origin:         "https://staging-app.zentrix.cash",
			expectedStatus: http.StatusNoContent,
			expectAllow:    false,
		},
		{
			name:           "Cloudflare Pages preview domain is rejected unless explicitly configured",
			origin:         "https://feat-branch-123.pages.dev",
			expectedStatus: http.StatusNoContent,
			expectAllow:    false,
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
			e.Use(CORS(allowed...))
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

func TestCORS_EmptyOriginsRejectsAll(t *testing.T) {
	e := echo.New()
	e.Use(CORS()) // empty allowed origins
	e.GET("/api/v1/ping", func(c echo.Context) error {
		return c.String(http.StatusOK, "pong")
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	req.Header.Set(echo.HeaderOrigin, "http://localhost:3000")
	rec := httptest.NewRecorder()

	e.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, rec.Header().Get(echo.HeaderAccessControlAllowOrigin))
}

func TestCORS_ActualRequestWithAllowedOrigin(t *testing.T) {
	e := echo.New()
	e.Use(CORS("https://app.zentrix.cash"))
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
