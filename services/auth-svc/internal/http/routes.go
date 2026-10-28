package http

import (
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/swagger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	_ "github.com/zentrix-app/zentrix-backend-go/services/auth-svc/docs"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/middleware"
)

// Handlers aggregates all HTTP handlers for route registration.
type Handlers struct {
	AuthHandler *AuthHandler
}

// SetupRoutes registers production API routes under /api/v1 and metrics.
func SetupRoutes(app *fiber.App, handlers Handlers, metrics *telemetry.Metrics, jwtManager *security.JWTManager) {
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
	authGroup.Post("/login", handlers.AuthHandler.Login)
	authGroup.Post("/admin/login", handlers.AuthHandler.AdminLogin)
	authGroup.Post("/sso/authorize", handlers.AuthHandler.SSOAuthorize)
	authGroup.Post("/sso/callback", handlers.AuthHandler.SSOLogin)
	authGroup.Post("/token/refresh", handlers.AuthHandler.RefreshToken)

	protected := authGroup.Group("", middleware.AuthMiddleware(jwtManager))
	protected.Get("/me", handlers.AuthHandler.GetProfile)
}

func healthCheck(c *fiber.Ctx) error {
	return response.Success(c, fiber.StatusOK, "ok", fiber.Map{
		"service": "auth-svc",
		"status":  "up",
	})
}
