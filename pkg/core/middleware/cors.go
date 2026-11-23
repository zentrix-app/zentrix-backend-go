package middleware

import (
	"net/http"
	"os"
	"strings"

	"github.com/labstack/echo/v4"
	echoMw "github.com/labstack/echo/v4/middleware"
)

// DefaultAllowedOrigins defines standard trusted origins for Zentrix frontends.
var DefaultAllowedOrigins = []string{
	"https://app.zentrix.cash",
	"https://staging-app.zentrix.cash",
	"https://zentrix.cash",
	"https://staging.zentrix.cash",
	"http://localhost:3000",
	"http://localhost:3001",
	"http://127.0.0.1:3000",
	"http://127.0.0.1:3001",
}

// CORS returns an Echo middleware configuring Cross-Origin Resource Sharing.
// It supports production/staging domains, localhost development on any port,
// Cloudflare Pages/Workers preview domains (*.pages.dev, *.workers.dev),
// and custom origins supplied via the CORS_ALLOWED_ORIGINS environment variable (comma-separated or wildcard).
func CORS() echo.MiddlewareFunc {
	return echoMw.CORSWithConfig(echoMw.CORSConfig{
		AllowCredentials: true,
		AllowMethods: []string{
			http.MethodGet,
			http.MethodPost,
			http.MethodPut,
			http.MethodPatch,
			http.MethodDelete,
			http.MethodHead,
			http.MethodOptions,
		},
		AllowHeaders: []string{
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
		},
		ExposeHeaders: []string{
			echo.HeaderXRequestID,
			echo.HeaderContentLength,
			"Content-Disposition",
		},
		MaxAge:          86400, // 24 hours
		AllowOriginFunc: isOriginAllowed,
	})
}

// isOriginAllowed validates whether an origin is permitted by Zentrix policy.
func isOriginAllowed(origin string) (bool, error) {
	if origin == "" {
		return false, nil
	}

	// 1. Check custom origins from environment (comma-separated or wildcard)
	if envOrigins := os.Getenv("CORS_ALLOWED_ORIGINS"); envOrigins != "" {
		if envOrigins == "*" {
			return true, nil
		}
		for _, o := range strings.Split(envOrigins, ",") {
			if strings.TrimSpace(o) == origin {
				return true, nil
			}
		}
	}

	// 2. Predefined production & development origins
	for _, allowed := range DefaultAllowedOrigins {
		if origin == allowed {
			return true, nil
		}
	}

	// 3. Match Cloudflare Pages, Workers, Zentrix subdomains, and localhost with arbitrary ports
	lower := strings.ToLower(origin)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		host := lower
		if strings.HasPrefix(lower, "https://") {
			host = strings.TrimPrefix(lower, "https://")
		} else {
			host = strings.TrimPrefix(lower, "http://")
		}

		// Strip port if present
		if idx := strings.Index(host, ":"); idx != -1 {
			host = host[:idx]
		}

		// Allow localhost / 127.0.0.1 on any port for dev
		if host == "localhost" || host == "127.0.0.1" {
			return true, nil
		}

		// Allow any *.pages.dev, *.workers.dev, *.zentrix.cash or zentrix.cash
		if strings.HasSuffix(host, ".pages.dev") ||
			strings.HasSuffix(host, ".workers.dev") ||
			strings.HasSuffix(host, ".zentrix.cash") ||
			host == "zentrix.cash" {
			return true, nil
		}
	}

	return false, nil
}
