// // @title           Auth Service API
// // @version         1.0
// // @description     Authentication service API
// // @termsOfService  http://swagger.io/terms/

// // @contact.name   API Support
// // @contact.url    http://www.swagger.io/support
// // @contact.email  support@swagger.io

// // @license.name  Apache 2.0
// // @license.url   http://www.apache.org/licenses/LICENSE-2.0.html

// // @host      localhost:8080
// // @BasePath  /

// // @securityDefinitions.apikey BearerAuth
// // @in header
// // @name Authorization
// package main

// import (
// 	"context"
// 	"log"
// 	"os"
// 	"os/signal"
// 	"syscall"
// 	"time"

// 	"github.com/joho/godotenv"
// 	"github.com/taititans/bitzap/auth-svc/internal/config"
// 	"github.com/taititans/bitzap/auth-svc/internal/di"

// 	_ "github.com/taititans/bitzap/auth-svc/docs" // swagger docs
// )

// func main() {
// 	// Load environment variables from .env file
// 	if err := godotenv.Load(); err != nil {
// 		if err := godotenv.Load("../.env"); err != nil {
// 			log.Println("Warning: .env file not found, using system environment variables")
// 		}
// 	}

// 	// Load configuration from environment variables
// 	cfg := config.LoadConfig()

// 	// Initialize app with dependency injection
// 	app, cleanup, err := di.InitializeApp(cfg)
// 	if err != nil {
// 		log.Fatalf("Failed to initialize application: %v", err)
// 	}
// 	defer cleanup()

// 	swaggerURL := "http://localhost:" + cfg.Server.Port + "/swagger/"
// 	log.Printf(" Swagger documentation available at: %s", swaggerURL)
// 	log.Printf(" Server starting on :%s", cfg.Server.Port)

// 	serverErrors := make(chan error, 1)

// 	go func() {
// 		serverErrors <- app.FiberApp.Listen(":" + cfg.Server.Port)
// 	}()

// 	quit := make(chan os.Signal, 1)
// 	signal.Notify(quit, os.Interrupt, syscall.SIGTERM)

// 	select {
// 	case err := <-serverErrors:
// 		if err != nil {
// 			log.Printf("Server stopped unexpectedly: %v", err)
// 		}
// 	case sig := <-quit:
// 		log.Printf("Shutdown signal received: %s", sig.String())
// 		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
// 		defer cancel()

// 		if err := app.FiberApp.ShutdownWithContext(ctx); err != nil {
// 			log.Printf("Server forced to shutdown: %v", err)
// 		}

// 		if err := <-serverErrors; err != nil {
// 			log.Printf("Server stopped with error: %v", err)
// 		}
// 	}

// 	signal.Stop(quit)
// 	log.Println("Server shut down cleanly")
// }

package main

import (
	"log"

	// "github.com/gofiber/fiber/v2"
	"github.com/joho/godotenv"
	// "github.com/khuongphamduyme-commits/go-core/auth-svc/internal/controller/auth"
	// "github.com/khuongphamduyme-commits/go-core/auth-svc/internal/util"
	// "go.uber.org/zap"

	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/config"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/di"

	// _ "github.com/khuongphamduyme-commits/go-core/auth-svc/docs" // swagger docs
)

func main() {
	// Load environment variables from .env file
	if err := godotenv.Load(); err != nil {
		if err := godotenv.Load("../.env"); err != nil {
			log.Println("Warning: .env file not found, using system environment variables")
		}
	}

	// Load configuration from environment variables
	cfg := config.LoadConfig()

	// Initialize app with dependency injection
	app, cleanup, err := di.InitializeApp(cfg)
	if err != nil {
		log.Fatalf("Failed to initialize application: %v", err)
	}
	defer cleanup()

	swaggerURL := "http://localhost:" + cfg.Server.Port + "/swagger/"
	log.Printf(" Swagger documentation available at: %s", swaggerURL)
	log.Printf(" Server starting on :%s", cfg.Server.Port)

	serverErrors := make(chan error, 1)

	go func() {
		serverErrors <- app.FiberApp.Listen(":" + cfg.Server.Port)
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt, syscall.SIGTERM)

	select {
	case err := <-serverErrors:
		if err != nil {
			log.Printf("Server stopped unexpectedly: %v", err)
		}
	case sig := <-quit:
		log.Printf("Shutdown signal received: %s", sig.String())
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := app.FiberApp.ShutdownWithContext(ctx); err != nil {
			log.Printf("Server forced to shutdown: %v", err)
		}

		if err := <-serverErrors; err != nil {
			log.Printf("Server stopped with error: %v", err)
		}
	}

	signal.Stop(quit)
	log.Println("Server shut down cleanly")
}
