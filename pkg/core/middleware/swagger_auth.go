package middleware

import (
	"crypto/subtle"
	"net/http"
	"os"
	"strings"

	"github.com/labstack/echo/v4"
)

const (
	defaultSwaggerRealm = `Basic realm="Zentrix API Documentation"`
)

// IsSwaggerEnabled determines if Swagger endpoints are enabled.
// If SWAGGER_ENABLED is set to "false" or "0", returns false.
// If SWAGGER_ENABLED is set to "true" or "1", returns true.
// If SWAGGER_ENABLED is unset/empty:
//   - returns false if APP_ENV or ENV is "production"
//   - returns true otherwise (development, staging, local)
func IsSwaggerEnabled() bool {
	enabled := os.Getenv("SWAGGER_ENABLED")
	if strings.EqualFold(enabled, "false") || enabled == "0" {
		return false
	}
	if strings.EqualFold(enabled, "true") || enabled == "1" {
		return true
	}
	env := os.Getenv("APP_ENV")
	if env == "" {
		env = os.Getenv("ENV")
	}
	return !strings.EqualFold(env, "production")
}

func isDeveloperEnv(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "", "local", "development", "test":
		return true
	}
	return false
}

// SwaggerBasicAuth returns an Echo middleware that protects any path starting with /swagger.
// 1. Checks if Swagger is enabled via IsSwaggerEnabled(). If disabled, immediately returns 404 Not Found.
// 2. If Swagger is enabled:
//   - SWAGGER_USER and SWAGGER_PASSWORD are required; without them every request is rejected with 401.
//   - Only on a developer machine (APP_ENV unset, local, development or test) do missing credentials mean open access.
func SwaggerBasicAuth() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			path := c.Request().URL.Path
			// Only intercept routes starting with /swagger
			if !strings.HasPrefix(path, "/swagger") {
				return next(c)
			}

			// 1. Check if swagger is enabled
			if !IsSwaggerEnabled() {
				return echo.NewHTTPError(http.StatusNotFound, "Not Found")
			}

			expectedUser := os.Getenv("SWAGGER_USER")
			expectedPass := os.Getenv("SWAGGER_PASSWORD")

			env := os.Getenv("APP_ENV")
			if env == "" {
				env = os.Getenv("ENV")
			}
			// A public environment, staging included, never shows the API map to strangers
			if !isDeveloperEnv(env) && (expectedUser == "" || expectedPass == "") {
				c.Response().Header().Set(echo.HeaderWWWAuthenticate, defaultSwaggerRealm)
				return echo.NewHTTPError(http.StatusUnauthorized, "Unauthorized: Swagger credentials must be configured")
			}

			// On a developer machine, if no credentials are configured, allow open access
			if expectedUser == "" || expectedPass == "" {
				return next(c)
			}

			user, pass, ok := c.Request().BasicAuth()
			if !ok {
				c.Response().Header().Set(echo.HeaderWWWAuthenticate, defaultSwaggerRealm)
				return echo.NewHTTPError(http.StatusUnauthorized, "Unauthorized: Swagger documentation requires authentication")
			}

			userMatch := subtle.ConstantTimeCompare([]byte(user), []byte(expectedUser)) == 1
			passMatch := subtle.ConstantTimeCompare([]byte(pass), []byte(expectedPass)) == 1

			if !userMatch || !passMatch {
				c.Response().Header().Set(echo.HeaderWWWAuthenticate, defaultSwaggerRealm)
				return echo.NewHTTPError(http.StatusUnauthorized, "Unauthorized: Invalid credentials")
			}

			return next(c)
		}
	}
}
