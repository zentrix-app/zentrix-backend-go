// @title Zentrix Auth Service API
// @version 1.0
// @description Service Quản lý Định danh, Phân quyền (Broker SSO & Admin 2FA) cho hệ thống Zentrix Affiliate.
// @host localhost:8080
// @BasePath /api/v1
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and JWT token.
package main

import (
	"context"
	"errors"
	"log"
	nethttp "net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/joho/godotenv"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/config"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/di"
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
	app, cleanup, err := di.InitApp(cfg)
	if err != nil {
		log.Fatalf("Failed to initialize application: %v", err)
	}
	defer cleanup()

	swaggerURL := "http://localhost:" + cfg.Server.Port + "/swagger/"
	log.Printf(" Swagger documentation available at: %s", swaggerURL)
	log.Printf(" Server starting on :%s", cfg.Server.Port)

	serverErrors := make(chan error, 1)

	go func() {
		if err := app.Echo.Start(":" + cfg.Server.Port); err != nil && !errors.Is(err, nethttp.ErrServerClosed) {
			serverErrors <- err
		}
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

		if err := app.Echo.Shutdown(ctx); err != nil {
			log.Printf("Server forced to shutdown: %v", err)
		}

		if err := <-serverErrors; err != nil {
			log.Printf("Server stopped with error: %v", err)
		}
	}

	signal.Stop(quit)
	log.Println("Server shut down cleanly")
}
