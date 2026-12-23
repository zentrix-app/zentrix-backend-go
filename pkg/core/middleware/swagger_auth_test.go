package middleware

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsSwaggerEnabled(t *testing.T) {
	t.Run("Disabled explicitly by SWAGGER_ENABLED=false", func(t *testing.T) {
		t.Setenv("SWAGGER_ENABLED", "false")
		t.Setenv("APP_ENV", "development")
		assert.False(t, IsSwaggerEnabled())
	})

	t.Run("Disabled explicitly by SWAGGER_ENABLED=0", func(t *testing.T) {
		t.Setenv("SWAGGER_ENABLED", "0")
		t.Setenv("APP_ENV", "development")
		assert.False(t, IsSwaggerEnabled())
	})

	t.Run("Enabled explicitly by SWAGGER_ENABLED=true in production", func(t *testing.T) {
		t.Setenv("SWAGGER_ENABLED", "true")
		t.Setenv("APP_ENV", "production")
		assert.True(t, IsSwaggerEnabled())
	})

	t.Run("Default disabled in production", func(t *testing.T) {
		os.Unsetenv("SWAGGER_ENABLED")
		t.Setenv("APP_ENV", "production")
		assert.False(t, IsSwaggerEnabled())
	})

	t.Run("Default enabled in development", func(t *testing.T) {
		os.Unsetenv("SWAGGER_ENABLED")
		t.Setenv("APP_ENV", "development")
		assert.True(t, IsSwaggerEnabled())
	})
}

func TestSwaggerBasicAuth(t *testing.T) {
	e := echo.New()
	dummyHandler := func(c echo.Context) error {
		return c.String(http.StatusOK, "welcome")
	}

	t.Run("DisabledSwagger_Returns404", func(t *testing.T) {
		t.Setenv("SWAGGER_ENABLED", "false")

		req := httptest.NewRequest(http.MethodGet, "/swagger/index.html", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)

		mw := SwaggerBasicAuth()
		handler := mw(dummyHandler)

		err := handler(c)
		require.Error(t, err)

		he, ok := err.(*echo.HTTPError)
		require.True(t, ok)
		assert.Equal(t, http.StatusNotFound, he.Code)
	})

	t.Run("Production_DefaultDisabled_Returns404", func(t *testing.T) {
		os.Unsetenv("SWAGGER_ENABLED")
		t.Setenv("APP_ENV", "production")

		req := httptest.NewRequest(http.MethodGet, "/swagger/index.html", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)

		mw := SwaggerBasicAuth()
		handler := mw(dummyHandler)

		err := handler(c)
		require.Error(t, err)

		he, ok := err.(*echo.HTTPError)
		require.True(t, ok)
		assert.Equal(t, http.StatusNotFound, he.Code)
	})

	t.Run("Production_EnabledWithoutCredentials_Returns401", func(t *testing.T) {
		t.Setenv("SWAGGER_ENABLED", "true")
		t.Setenv("APP_ENV", "production")
		os.Unsetenv("SWAGGER_USER")
		os.Unsetenv("SWAGGER_PASSWORD")

		req := httptest.NewRequest(http.MethodGet, "/swagger/index.html", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)

		mw := SwaggerBasicAuth()
		handler := mw(dummyHandler)

		err := handler(c)
		require.Error(t, err)

		he, ok := err.(*echo.HTTPError)
		require.True(t, ok)
		assert.Equal(t, http.StatusUnauthorized, he.Code)
	})

	t.Run("Staging_WithoutCredentials_Returns401", func(t *testing.T) {
		t.Setenv("APP_ENV", "staging")
		t.Setenv("SWAGGER_ENABLED", "")
		t.Setenv("SWAGGER_USER", "")
		t.Setenv("SWAGGER_PASSWORD", "")

		c := e.NewContext(httptest.NewRequest(http.MethodGet, "/swagger/index.html", nil), httptest.NewRecorder())
		he, ok := SwaggerBasicAuth()(dummyHandler)(c).(*echo.HTTPError)
		require.True(t, ok)
		assert.Equal(t, http.StatusUnauthorized, he.Code)
	})

	t.Run("NonSwaggerPath_BypassesAuthEvenWhenEnvSet", func(t *testing.T) {
		t.Setenv("SWAGGER_USER", "admin")
		t.Setenv("SWAGGER_PASSWORD", "secret123")

		req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)

		mw := SwaggerBasicAuth()
		handler := mw(dummyHandler)

		err := handler(c)
		require.NoError(t, err)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "welcome", rec.Body.String())
	})

	t.Run("SwaggerPath_UnsetEnv_AllowsPublicAccess", func(t *testing.T) {
		os.Unsetenv("SWAGGER_USER")
		os.Unsetenv("SWAGGER_PASSWORD")

		req := httptest.NewRequest(http.MethodGet, "/swagger/index.html", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)

		mw := SwaggerBasicAuth()
		handler := mw(dummyHandler)

		err := handler(c)
		require.NoError(t, err)
		assert.Equal(t, http.StatusOK, rec.Code)
	})

	t.Run("SwaggerPath_EnvSet_MissingAuthHeader_Returns401", func(t *testing.T) {
		t.Setenv("SWAGGER_USER", "zentrix")
		t.Setenv("SWAGGER_PASSWORD", "supersecret")

		req := httptest.NewRequest(http.MethodGet, "/swagger/index.html", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)

		mw := SwaggerBasicAuth()
		handler := mw(dummyHandler)

		err := handler(c)
		require.Error(t, err)

		he, ok := err.(*echo.HTTPError)
		require.True(t, ok)
		assert.Equal(t, http.StatusUnauthorized, he.Code)
		assert.Equal(t, defaultSwaggerRealm, rec.Header().Get(echo.HeaderWWWAuthenticate))
	})

	t.Run("SwaggerPath_EnvSet_InvalidCredentials_Returns401", func(t *testing.T) {
		t.Setenv("SWAGGER_USER", "zentrix")
		t.Setenv("SWAGGER_PASSWORD", "supersecret")

		req := httptest.NewRequest(http.MethodGet, "/swagger/auth/doc.json", nil)
		authHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte("zentrix:wrongpass"))
		req.Header.Set(echo.HeaderAuthorization, authHeader)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)

		mw := SwaggerBasicAuth()
		handler := mw(dummyHandler)

		err := handler(c)
		require.Error(t, err)

		he, ok := err.(*echo.HTTPError)
		require.True(t, ok)
		assert.Equal(t, http.StatusUnauthorized, he.Code)
		assert.Equal(t, defaultSwaggerRealm, rec.Header().Get(echo.HeaderWWWAuthenticate))
	})

	t.Run("SwaggerPath_EnvSet_ValidCredentials_Returns200", func(t *testing.T) {
		t.Setenv("SWAGGER_USER", "zentrix")
		t.Setenv("SWAGGER_PASSWORD", "supersecret")

		req := httptest.NewRequest(http.MethodGet, "/swagger/auth/doc.json", nil)
		authHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte("zentrix:supersecret"))
		req.Header.Set(echo.HeaderAuthorization, authHeader)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)

		mw := SwaggerBasicAuth()
		handler := mw(dummyHandler)

		err := handler(c)
		require.NoError(t, err)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "welcome", rec.Body.String())
	})
}
