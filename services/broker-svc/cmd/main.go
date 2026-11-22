// @title Zentrix Broker Ingestion Service API
// @version 1.0
// @description Microservice Ingestion & Adapter tiếp nhận báo cáo sàn (MT4/MT5 CSV & Webhooks) cho hệ thống Zentrix Affiliate.
// @BasePath /api/v1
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
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/module"
)

func main() {
	m, err := module.New()
	if err != nil {
		log.Fatalf("Failed to initialize broker service: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := app.Run(ctx, m.ServerConfig(), m); err != nil {
		log.Fatalf("broker-svc stopped: %v", err)
	}
	log.Println("broker adapter service gracefully exited")
}
