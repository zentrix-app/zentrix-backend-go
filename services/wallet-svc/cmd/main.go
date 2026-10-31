// @title Zentrix Wallet & Affiliate Service API
// @version 1.0
// @description Microservice Quản lý Sổ cái, Cây Affiliate F0/F1/F2, Giao kèo hoa hồng R1/R2 và Rút tiền BEP-20.
// @host localhost:8081
// @BasePath /api/v1/wallet
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and JWT token.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/config"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/di"
)

func main() {
	cfg := config.LoadConfig()
	port := cfg.Server.Port

	appContainer, cleanup, err := di.InitApp(cfg)
	if err != nil {
		log.Fatalf("failed to initialize wallet service: %v", err)
	}
	defer cleanup()

	if cfg.IsSwaggerEnabled() {
		log.Printf(" Swagger documentation available at: %s", cfg.SwaggerURL())
	} else {
		log.Println(" Swagger documentation is disabled")
	}

	serverErrors := make(chan error, 1)
	go func() {
		log.Printf("Wallet service starting on :%s", port)
		serverErrors <- appContainer.Fiber.Listen(":" + port)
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
		_ = appContainer.Fiber.ShutdownWithContext(ctx)
	}

	log.Println("Wallet service shut down cleanly")
}
