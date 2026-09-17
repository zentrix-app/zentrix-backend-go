// package di

// import (
// 	"github.com/gofiber/fiber/v2"
// )

// // App holds all application dependencies
// type App struct {
// 	// Config   *config.Config
// 	FiberApp *fiber.App
// 	Cleanup  func()
// }


package di

import (
	"github.com/gofiber/fiber/v2"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/config"
)

// App holds all application dependencies
type App struct {
	Config   *config.Config
	FiberApp *fiber.App
	Cleanup  func()
}
