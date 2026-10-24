package di

import (
	"github.com/gofiber/fiber/v2"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/config"
)

// App holds all application dependencies.
type App struct {
	Config   *config.Config
	FiberApp *fiber.App
	Cleanup  func()
}
