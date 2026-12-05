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

// SwaggerBasicAuth returns an Echo middleware that protects any path starting with /swagger.
// 1. Checks if Swagger is enabled via IsSwaggerEnabled(). If disabled, immediately returns 404 Not Found.
// 2. If Swagger is enabled:
//   - In production (if SWAGGER_ENABLED is explicitly forced to true): credentials SWAGGER_USER and SWAGGER_PASSWORD
//     are strictly required; missing credentials reject with 401 Unauthorized.
//   - Outside production: if SWAGGER_USER and SWAGGER_PASSWORD are set, enforces HTTP Basic Authentication.
//     If neither is set, allows open access for local development ease.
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
			isProd := strings.EqualFold(env, "production")

			// If in production and swagger was explicitly enabled, credentials must be set
			if isProd && (expectedUser == "" || expectedPass == "") {
				c.Response().Header().Set(echo.HeaderWWWAuthenticate, defaultSwaggerRealm)
				return echo.NewHTTPError(http.StatusUnauthorized, "Unauthorized: Swagger credentials must be configured in production")
			}

			// Outside production, if no credentials configured, allow open access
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
