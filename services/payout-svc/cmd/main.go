// @title Zentrix Blockchain Payout Service API
// @version 1.0
// @description Microservice Quản lý Hot Wallet, Ký lệnh rút BEP-20 USDT và Đối soát xác nhận 15 block BNB Smart Chain.
// @BasePath /api/v1
// @tag.name Payouts
// @tag.description Ký, gửi và theo dõi lệnh chi trả USDT trên BNB Smart Chain.<br>![Luồng chi trả](flows/payouts.svg)
// @tag.name System
// @tag.description Kiểm tra tình trạng dịch vụ.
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
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/module"
)

func main() {
	m, err := module.New()
	if err != nil {
		log.Fatalf("Failed to initialize payout service: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := app.Run(ctx, m.ServerConfig(), m); err != nil {
		log.Fatalf("payout-svc stopped: %v", err)
	}
	log.Println("payout service gracefully exited")
}
