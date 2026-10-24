package middleware

import (
	"context"
	"strings"

	"github.com/gofiber/fiber/v2"
)

type contextKey string

const (
	IPAddressKey   contextKey = "ip_address"
	TimezoneKey    contextKey = "timezone"
	UserAgentKey   contextKey = "user_agent"
	AccessTokenKey contextKey = "access_token"
	UserIDKey      contextKey = "user_id"
	CallerKey      contextKey = "caller_claims"
)

// Context extracts IP, timezone, user-agent, and access token into locals and user context
func Context() fiber.Handler {
	return func(c *fiber.Ctx) error {
		ip := c.IP()
		if ip == "" {
			ip = c.Get("X-IP-Address")
		}
		if ip == "" {
			ip = c.Get("X-Forwarded-For")
		}

		tz := c.Get("X-Timezone")
		if tz == "" {
			tz = "Asia/Ho_Chi_Minh"
		}

		ua := c.Get("User-Agent")

		token := c.Get("Authorization")
		if token != "" {
			token = strings.TrimPrefix(token, "Bearer ")
		}

		c.Locals(string(IPAddressKey), ip)
		c.Locals(string(TimezoneKey), tz)
		c.Locals(string(UserAgentKey), ua)
		c.Locals(string(AccessTokenKey), token)

		ctx := c.UserContext()
		ctx = context.WithValue(ctx, IPAddressKey, ip)
		ctx = context.WithValue(ctx, TimezoneKey, tz)
		ctx = context.WithValue(ctx, UserAgentKey, ua)
		ctx = context.WithValue(ctx, AccessTokenKey, token)
		c.SetUserContext(ctx)

		return c.Next()
	}
}

// GetIPAddress gets IP from fiber ctx
func GetIPAddress(c *fiber.Ctx) string {
	if v, ok := c.Locals(string(IPAddressKey)).(string); ok {
		return v
	}
	return ""
}

// GetTimezone gets timezone from fiber ctx
func GetTimezone(c *fiber.Ctx) string {
	if v, ok := c.Locals(string(TimezoneKey)).(string); ok {
		return v
	}
	return "Asia/Ho_Chi_Minh"
}

// GetUserAgent gets user agent from fiber ctx
func GetUserAgent(c *fiber.Ctx) string {
	if v, ok := c.Locals(string(UserAgentKey)).(string); ok {
		return v
	}
	return ""
}

// GetAccessToken gets access token from standard context
func GetAccessToken(ctx context.Context) string {
	if v, ok := ctx.Value(AccessTokenKey).(string); ok {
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

// WithCaller binds CallerClaims to context
func WithCaller(ctx context.Context, caller any) context.Context {
	return context.WithValue(ctx, CallerKey, caller)
}

// GetCaller retrieves CallerClaims from context
func GetCaller(ctx context.Context) (any, bool) {
	v := ctx.Value(CallerKey)
	return v, v != nil
}
