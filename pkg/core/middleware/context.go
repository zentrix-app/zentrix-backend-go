package middleware

import (
	"context"

	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
)

type contextKey string

const (
	IPAddressKey contextKey = "ip_address"
	TimezoneKey  contextKey = "timezone"
	UserAgentKey contextKey = "user_agent"
	UserIDKey    contextKey = "user_id"
	CallerKey    contextKey = "caller_claims"

	// DefaultTimezone is used when the client sends no X-Timezone header.
	// Storage is always UTC; this only affects presentation.
	DefaultTimezone = "UTC"
)

// Context extracts IP, timezone and user-agent into echo context and request context.
func Context() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			ip := c.RealIP()

			tz := c.Request().Header.Get("X-Timezone")
			if tz == "" {
				tz = DefaultTimezone
			}

			ua := c.Request().UserAgent()

			c.Set(string(IPAddressKey), ip)
			c.Set(string(TimezoneKey), tz)
			c.Set(string(UserAgentKey), ua)

			ctx := c.Request().Context()
			ctx = context.WithValue(ctx, IPAddressKey, ip)
			ctx = context.WithValue(ctx, TimezoneKey, tz)
			ctx = context.WithValue(ctx, UserAgentKey, ua)
			c.SetRequest(c.Request().WithContext(ctx))

			return next(c)
		}
	}
}

// GetIPAddress gets IP from echo context
func GetIPAddress(c echo.Context) string {
	if c == nil {
		return ""
	}
	if v, ok := c.Get(string(IPAddressKey)).(string); ok {
		return v
	}
	return ""
}

// GetTimezone gets timezone from echo context
func GetTimezone(c echo.Context) string {
	if c == nil {
		return DefaultTimezone
	}
	if v, ok := c.Get(string(TimezoneKey)).(string); ok {
		return v
	}
	return DefaultTimezone
}

// GetUserAgent gets user agent from echo context
func GetUserAgent(c echo.Context) string {
	if c == nil {
		return ""
	}
	if v, ok := c.Get(string(UserAgentKey)).(string); ok {
		return v
	}
	return ""
}

// WithUserID binds UserID to context
func WithUserID(ctx context.Context, userID uint) context.Context {
	return context.WithValue(ctx, UserIDKey, userID)
}

// GetUserID retrieves UserID from context
func GetUserID(ctx context.Context) (uint, bool) {
	v, ok := ctx.Value(UserIDKey).(uint)
	return v, ok
}

// WithCaller binds the authenticated caller to context.
func WithCaller(ctx context.Context, caller *security.CallerClaims) context.Context {
	return context.WithValue(ctx, CallerKey, caller)
}

// GetCaller retrieves the authenticated caller from context.
func GetCaller(ctx context.Context) (*security.CallerClaims, bool) {
	v, ok := ctx.Value(CallerKey).(*security.CallerClaims)
	return v, ok && v != nil
}
