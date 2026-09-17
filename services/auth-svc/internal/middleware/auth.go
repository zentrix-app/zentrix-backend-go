package middleware

import (
	"github.com/gofiber/fiber/v2"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/config"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/util"
)

func AuthMiddleware() fiber.Handler {
	secretKey := config.GetSecretKey()

	return func(c *fiber.Ctx) error {
		userID, err := util.GetUserIDFromToken(c, secretKey)
		if err != nil {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Unauthorized: " + err.Error(),
			})
		}
		c.Locals("userID", userID)

		ctx := util.WithUserID(c.UserContext(), userID)
		c.SetUserContext(ctx)

		return c.Next()
	}
}
