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

// SwaggerBasicAuth returns an Echo middleware that protects any path starting with /swagger
// using HTTP Basic Authentication if SWAGGER_USER and SWAGGER_PASSWORD environment variables
// are defined. If either variable is empty, it acts as an open passthrough (e.g. for local dev).
func SwaggerBasicAuth() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			path := c.Request().URL.Path
			// Only intercept routes starting with /swagger
			if !strings.HasPrefix(path, "/swagger") {
				return next(c)
			}

			expectedUser := os.Getenv("SWAGGER_USER")
			expectedPass := os.Getenv("SWAGGER_PASSWORD")

			// If no credentials configured, allow open access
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
