package routes

import (
	"github.com/gofiber/fiber/v2"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/controller/auth"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/util"
)

// Controllers aggregates all HTTP controllers for route registration.
type Controllers struct {
	AuthController auth.AuthControllerInterface
}

// SetupRoutes registers production API routes under /api/v1.
func SetupRoutes(app *fiber.App, controllers Controllers) {
	app.Get("/health", healthCheck)

	api := app.Group("/api/v1")
	api.Get("/health", healthCheck)

	registerAuthRoutes(api, controllers)
}

func healthCheck(c *fiber.Ctx) error {
	return util.SuccessResponse(c, fiber.StatusOK, "ok", fiber.Map{
		"service": "auth-svc",
		"status":  "up",
	})
}
