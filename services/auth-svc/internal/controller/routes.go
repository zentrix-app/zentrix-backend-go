package controller

import (
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/swagger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	_ "github.com/zentrix-app/zentrix-backend-go/services/auth-svc/docs"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/middleware"
)

// Controllers aggregates all HTTP controllers for route registration.
type Controllers struct {
	AuthController *AuthController
}

// SetupRoutes registers production API routes under /api/v1 and metrics.
func SetupRoutes(app *fiber.App, controllers Controllers, metrics *telemetry.Metrics, jwtManager *security.JWTManager) {
	app.Get("/swagger/*", swagger.HandlerDefault)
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
	authGroup.Post("/admin/login", controllers.AuthController.AdminLogin)
	authGroup.Post("/sso/callback", controllers.AuthController.SSOLogin)
	authGroup.Post("/sso/exchange", controllers.AuthController.SSOLogin)

	protected := authGroup.Group("", middleware.AuthMiddleware(jwtManager))
	protected.Get("/me", controllers.AuthController.GetProfile)
}

func healthCheck(c *fiber.Ctx) error {
	return response.Success(c, fiber.StatusOK, "ok", fiber.Map{
		"service": "auth-svc",
		"status":  "up",
	})
}
