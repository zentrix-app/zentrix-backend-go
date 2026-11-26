package middleware

import (
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
	echoMw "github.com/labstack/echo/v4/middleware"
)

// CORSConfig defines configuration options for the CORS middleware.
type CORSConfig struct {
	// AllowedOrigins is the list of exact origins permitted to make cross-origin requests.
	// Empty list means no cross-origin requests are allowed.
	AllowedOrigins []string

	// AllowCredentials indicates whether the request can include user credentials like cookies, HTTP auth.
	AllowCredentials bool

	// AllowMethods is a list of methods allowed for CORS requests.
	AllowMethods []string

	// AllowHeaders is a list of headers allowed for CORS requests.
	AllowHeaders []string

	// ExposeHeaders is a list of headers safe to expose to the client.
	ExposeHeaders []string

	// MaxAge indicates how long (in seconds) the results of a preflight request can be cached.
	MaxAge int
}

// CORS returns an Echo middleware configuring Cross-Origin Resource Sharing.
// It accepts allowed origins as variadic strings and enforces strict exact match.
func CORS(allowedOrigins ...string) echo.MiddlewareFunc {
	return CORSWithOrigins(allowedOrigins)
}

// CORSWithOrigins returns an Echo middleware with standard defaults and the provided allowed origins.
func CORSWithOrigins(allowedOrigins []string) echo.MiddlewareFunc {
	return CORSWithConfig(CORSConfig{
		AllowedOrigins:   allowedOrigins,
		AllowCredentials: true,
	})
}

// CORSWithConfig returns an Echo middleware configuring CORS based on the provided CORSConfig.
// It normalizes all allowed origins (lowercase, trailing slash stripped, trimmed) and builds
// a lookup set for O(1) matching with zero runtime allocations per request.
func CORSWithConfig(cfg CORSConfig) echo.MiddlewareFunc {
	allowedMap := make(map[string]struct{}, len(cfg.AllowedOrigins))
	for _, origin := range cfg.AllowedOrigins {
		cleaned := strings.ToLower(strings.TrimRight(strings.TrimSpace(origin), "/"))
		if cleaned != "" {
			allowedMap[cleaned] = struct{}{}
		}
	}

	allowMethods := cfg.AllowMethods
	if len(allowMethods) == 0 {
		allowMethods = []string{
			http.MethodGet,
			http.MethodPost,
			http.MethodPut,
			http.MethodPatch,
			http.MethodDelete,
			http.MethodHead,
			http.MethodOptions,
		}
	}

	allowHeaders := cfg.AllowHeaders
	if len(allowHeaders) == 0 {
		allowHeaders = []string{
			echo.HeaderOrigin,
			echo.HeaderContentType,
			echo.HeaderAccept,
			echo.HeaderAuthorization,
			echo.HeaderXRequestID,
			"X-Tenant-ID",
			"X-Forwarded-For",
			"X-Requested-With",
			"Cache-Control",
			"If-Modified-Since",
			"X-Auth-Service-API-Key",
			"X-Wallet-Service-API-Key",
			"X-Broker-Service-API-Key",
			"X-Payout-Service-API-Key",
			"X-Notification-Service-API-Key",
			"X-Analytics-Service-API-Key",
		}
	}

	exposeHeaders := cfg.ExposeHeaders
	if len(exposeHeaders) == 0 {
		exposeHeaders = []string{
			echo.HeaderXRequestID,
			echo.HeaderContentLength,
			"Content-Disposition",
		}
	}

	maxAge := cfg.MaxAge
	if maxAge <= 0 {
		maxAge = 86400 // 24 hours
	}

	return echoMw.CORSWithConfig(echoMw.CORSConfig{
		AllowCredentials: cfg.AllowCredentials,
		AllowMethods:     allowMethods,
		AllowHeaders:     allowHeaders,
		ExposeHeaders:    exposeHeaders,
		MaxAge:           maxAge,
		AllowOriginFunc: func(origin string) (bool, error) {
			if origin == "" || len(allowedMap) == 0 {
				return false, nil
			}
			cleaned := strings.ToLower(strings.TrimRight(strings.TrimSpace(origin), "/"))
			_, ok := allowedMap[cleaned]
			return ok, nil
		},
	})
}
