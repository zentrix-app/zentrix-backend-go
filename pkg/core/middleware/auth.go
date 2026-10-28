package middleware

import (
	"github.com/gofiber/fiber/v2"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
)

// RequireAdminToken accepts only a valid admin access token. It is meant for
// internal services (payout, notification, broker admin APIs) that no
// trader or IB should ever call. It fails closed when jwtManager is nil.
func RequireAdminToken(jwtManager *security.JWTManager) fiber.Handler {
	return func(c *fiber.Ctx) error {
		authHeader := c.Get("Authorization")
		if authHeader == "" {
			return response.Unauthorized(c, "Authorization header required")
		}
		caller, err := jwtManager.ExtractCaller(authHeader)
		if err != nil {
			return response.Unauthorized(c, "Invalid token")
		}
		if !caller.IsAdmin {
			return response.Forbidden(c, "admin access required")
		}
		c.Locals("caller", caller)
		c.SetUserContext(WithCaller(c.UserContext(), caller))
		return c.Next()
	}
}
