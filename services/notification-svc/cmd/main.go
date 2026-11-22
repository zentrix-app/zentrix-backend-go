// @title Zentrix Notification & Alert Service API
// @version 1.0
// @description Microservice Gửi OTP Email, Biên lai rút tiền on-chain & Alert cảnh báo cho hệ thống Zentrix Affiliate.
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
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/module"
)

func main() {
	m, err := module.New()
	if err != nil {
		log.Fatalf("Failed to initialize notification service: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := app.Run(ctx, m.ServerConfig(), m); err != nil {
		log.Fatalf("notification-svc stopped: %v", err)
	}
	log.Println("notification service gracefully exited")
}
