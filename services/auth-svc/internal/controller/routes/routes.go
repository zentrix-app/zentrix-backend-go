package routes

import (
	"github.com/gofiber/fiber/v2"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/controller/auth"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/middleware"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/observability"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
)

// Controllers aggregates all HTTP controllers for route registration.
type Controllers struct {
	AuthController *auth.AuthController
}

// SetupRoutes registers production API routes under /api/v1 and metrics.
func SetupRoutes(app *fiber.App, controllers Controllers, metrics *observability.Metrics, jwtManager *security.JWTManager) {
	app.Get("/health", healthCheck)
	if metrics != nil {
		app.Get("/metrics", metrics.Handler)
	}

	api := app.Group("/api/v1")
	api.Get("/health", healthCheck)
	if metrics != nil {
		api.Get("/metrics", metrics.Handler)
	}

	// Auth routes
	authGroup := api.Group("/auth")
	authGroup.Post("/login", controllers.AuthController.Login)

	protected := authGroup.Group("", middleware.AuthMiddleware(jwtManager))
	protected.Get("/me", controllers.AuthController.GetProfile)
}

func healthCheck(c *fiber.Ctx) error {
	return response.Success(c, fiber.StatusOK, "ok", fiber.Map{
		"service": "auth-svc",
		"status":  "up",
	})
}
