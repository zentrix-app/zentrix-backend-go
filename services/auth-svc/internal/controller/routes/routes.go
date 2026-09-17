package routes

import (
	"github.com/gofiber/fiber/v2"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/controller/auth"
)

type Controller struct {
	AuthController auth.AuthControllerInterface
}

func SetupRoutes(app *fiber.App, controller Controller) {
	app.Post("/login", controller.AuthController.Login)
}
