package routes

import (
	"github.com/gofiber/fiber/v2"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/middleware"
)

// registerAuthRoutes mounts public and protected auth endpoints.
func registerAuthRoutes(api fiber.Router, controllers Controllers) {
	authGroup := api.Group("/auth")

	// Public
	authGroup.Post("/login", controllers.AuthController.Login)

	// Protected
	protected := authGroup.Group("", middleware.AuthMiddleware())
	protected.Get("/me", controllers.AuthController.GetProfile)
}
