// @title Zentrix Wallet & Affiliate Service API
// @version 1.0
// @description Microservice Quản lý Sổ cái, Cây Affiliate F0/F1/F2, Giao kèo hoa hồng R1/R2 và Rút tiền BEP-20.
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

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/app"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/module"
)

func main() {
	m, err := module.New()
	if err != nil {
		log.Fatalf("Failed to initialize wallet service: %v", err)
	}
	cfg := m.ServerConfig()
	log.Printf(" Swagger documentation available at: http://localhost%s/swagger/", cfg.Addr)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := app.Run(ctx, cfg, m); err != nil {
		log.Fatalf("wallet-svc stopped: %v", err)
	}
	log.Println("Wallet service shut down cleanly")
}
