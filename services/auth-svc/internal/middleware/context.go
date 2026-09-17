package middleware

import (
	"context"
	"strings"

	"github.com/gofiber/fiber/v2"
)

// ContextKey type for context keys
type ContextKey string

const (
	// IPAddressKey is the context key for IP address
	IPAddressKey ContextKey = "ip_address"
	// TimezoneKey is the context key for timezone
	TimezoneKey ContextKey = "timezone"
	// UserAgentKey is the context key for user agent
	UserAgentKey ContextKey = "user_agent"
	// Token
	AccessTokenKey ContextKey = "access_token"
)

// ContextMiddleware extracts client information from headers and stores in context
func ContextMiddleware() fiber.Handler {
	return func(c *fiber.Ctx) error {
		// Extract IP address
		ipAddress := c.IP()
		if ipAddress == "" {
			ipAddress = c.Get("X-IP-Address")
		}
		if ipAddress == "" {
			ipAddress = c.Get("X-Forwarded-For")
		}

		// Extract timezone from X-Timezone header
		timezone := c.Get("X-Timezone")
		if timezone == "" {
			timezone = "Asia/Ho_Chi_Minh" // Default timezone
		}

		// Extract user agent
		userAgent := c.Get("User-Agent")

		// Extract access token from header
		accessToken := c.Get("Authorization")
		if accessToken != "" {
			accessToken = strings.TrimPrefix(accessToken, "Bearer ")
		}

		// Store in context
		c.Locals(string(IPAddressKey), ipAddress)
		c.Locals(string(TimezoneKey), timezone)
		c.Locals(string(UserAgentKey), userAgent)
		c.Locals(string(AccessTokenKey), accessToken)

		return c.Next()
	}
}

// SetContextData sets IP address, timezone and user agent data into the fiber context
func SetContextData(c *fiber.Ctx, ipAddress, timezone, userAgent string) {
	c.Locals(string(IPAddressKey), ipAddress)
	c.Locals(string(TimezoneKey), timezone)
	c.Locals(string(UserAgentKey), userAgent)
}

// GetIPAddress retrieves IP address from context
func GetIPAddress(c *fiber.Ctx) string {
	if ip, ok := c.Locals(string(IPAddressKey)).(string); ok {
		return ip
	}
	return ""
}

// GetTimezone retrieves timezone from context
func GetTimezone(c *fiber.Ctx) string {
	if tz, ok := c.Locals(string(TimezoneKey)).(string); ok {
		return tz
	}
	return "Asia/Ho_Chi_Minh"
}

// GetUserAgent retrieves user agent from context
func GetUserAgent(c *fiber.Ctx) string {
	if ua, ok := c.Locals(string(UserAgentKey)).(string); ok {
		return ua
	}
	return ""
}

// GetAccessToken retrieves access token from context
func GetAccessToken(ctx context.Context) string {
	if token, ok := ctx.Value(AccessTokenKey).(string); ok {
		return token
	}
	return ""
}
