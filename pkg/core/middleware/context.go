package middleware

import (
	"context"

	"github.com/gofiber/fiber/v2"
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

// Context extracts IP, timezone and user-agent into locals and user context.
//
// The client IP comes from c.IP(). Behind a gateway, configure fiber.Config
// ProxyHeader and TrustedProxies so c.IP() reports the real client instead of
// the gateway; raw forwarding headers are never trusted here.
func Context() fiber.Handler {
	return func(c *fiber.Ctx) error {
		ip := c.IP()

		tz := c.Get("X-Timezone")
		if tz == "" {
			tz = DefaultTimezone
		}

		ua := c.Get("User-Agent")

		c.Locals(string(IPAddressKey), ip)
		c.Locals(string(TimezoneKey), tz)
		c.Locals(string(UserAgentKey), ua)

		ctx := c.UserContext()
		ctx = context.WithValue(ctx, IPAddressKey, ip)
		ctx = context.WithValue(ctx, TimezoneKey, tz)
		ctx = context.WithValue(ctx, UserAgentKey, ua)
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
	return DefaultTimezone
}

// GetUserAgent gets user agent from fiber ctx
func GetUserAgent(c *fiber.Ctx) string {
	if v, ok := c.Locals(string(UserAgentKey)).(string); ok {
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
