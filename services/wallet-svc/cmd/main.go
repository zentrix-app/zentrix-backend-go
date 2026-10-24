package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
)

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8081"
	}

	appLogger := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{
		Level:  "info",
		Stdout: true,
		StSkip: 1,
	}))

	metrics := telemetry.NewMetrics("wallet_svc")

	app := fiber.New()
	app.Use(
		middleware.RequestID(),
		middleware.Logger(appLogger),
		middleware.ErrorLogger(appLogger),
		middleware.Context(),
		metrics.Middleware(),
	)

	// Health and metrics routes
	app.Get("/health", func(c *fiber.Ctx) error {
		return response.Success(c, fiber.StatusOK, "wallet service healthy", fiber.Map{
			"service": "wallet-svc",
			"status":  "up",
		})
	})
	app.Get("/metrics", metrics.Handler)

	api := app.Group("/api/v1/wallet")
	api.Get("/health", func(c *fiber.Ctx) error {
		return response.Success(c, fiber.StatusOK, "ok", fiber.Map{
			"service": "wallet-svc",
			"status":  "ready",
		})
	})

	serverErrors := make(chan error, 1)
	go func() {
		log.Printf("Wallet service starting on :%s", port)
		serverErrors <- app.Listen(":" + port)
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt, syscall.SIGTERM)

	select {
	case err := <-serverErrors:
		if err != nil {
			log.Printf("Server stopped: %v", err)
		}
	case sig := <-quit:
		log.Printf("Shutdown signal: %s", sig.String())
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = app.ShutdownWithContext(ctx)
	}

	log.Println("Wallet service shut down cleanly")
}
