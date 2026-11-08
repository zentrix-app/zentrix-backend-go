package middleware

import (
	"context"

	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
)

type contextKey string

const (
	IPAddressKey    contextKey = "ip_address"
	TimezoneKey     contextKey = "timezone"
	UserAgentKey    contextKey = "user_agent"
	UserIDKey       contextKey = "user_id"
	CallerKey       contextKey = "caller_claims"
	DefaultTimezone            = "UTC"

	HeaderXTimezone = "X-Timezone"

	LocalsCaller  = "caller"
	LocalsIsAdmin = "is_admin"
	LocalsUserID  = "user_id"
)

func Context() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			ip := c.RealIP()

			tz := c.Request().Header.Get(HeaderXTimezone)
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

func GetIPAddress(c echo.Context) string {
	if c == nil {
		return ""
	}
	if v, ok := c.Get(string(IPAddressKey)).(string); ok {
		return v
	}
	return ""
}

func GetTimezone(c echo.Context) string {
	if c == nil {
		return DefaultTimezone
	}
	if v, ok := c.Get(string(TimezoneKey)).(string); ok {
		return v
	}
	return DefaultTimezone
}

func GetUserAgent(c echo.Context) string {
	if c == nil {
		return ""
	}
	if v, ok := c.Get(string(UserAgentKey)).(string); ok {
		return v
	}
	return ""
}

func WithUserID(ctx context.Context, userID uint) context.Context {
	return context.WithValue(ctx, UserIDKey, userID)
}

func GetUserID(ctx context.Context) (uint, bool) {
	v, ok := ctx.Value(UserIDKey).(uint)
	return v, ok
}

func WithCaller(ctx context.Context, caller *security.CallerClaims) context.Context {
	return context.WithValue(ctx, CallerKey, caller)
}

func GetCaller(ctx context.Context) (*security.CallerClaims, bool) {
	v, ok := ctx.Value(CallerKey).(*security.CallerClaims)
	return v, ok && v != nil
}

// CallerFromContext extracts CallerClaims from the request context.
func CallerFromContext(ctx context.Context) (*security.CallerClaims, bool) {
	return GetCaller(ctx)
}
