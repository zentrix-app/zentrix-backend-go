package middleware

import (
	"github.com/gofiber/fiber/v2"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
)

// AuthMiddleware validates JWT bearer token and sets userID to context and locals.
func AuthMiddleware(jwtManager *security.JWTManager) fiber.Handler {
	return func(c *fiber.Ctx) error {
		authHeader := c.Get("Authorization")
		if authHeader == "" {
			return response.Unauthorized(c, "Authorization header required")
		}

		userID, err := jwtManager.ExtractUserID(authHeader)
		if err != nil {
			return response.Unauthorized(c, "Invalid token: "+err.Error())
		}

		c.Locals("userID", userID)
		ctx := middleware.WithUserID(c.UserContext(), userID)
		c.SetUserContext(ctx)

		return c.Next()
	}
}
