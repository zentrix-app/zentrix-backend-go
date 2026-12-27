// @title Zentrix Auth Service API
// @version 1.0
// @description Service Quản lý Định danh, Phân quyền (Broker SSO & Admin 2FA) cho hệ thống Zentrix Affiliate.
// @BasePath /api/v1
// @tag.name Auth
// @tag.description Đăng nhập qua SSO của sàn, đăng nhập admin, làm mới token, đăng xuất và xem hồ sơ của mình.<br>![Luồng đăng nhập SSO](flows/auth.svg)
// @tag.name Admin
// @tag.description Tài khoản admin, sàn (tenant) và kết nối của sàn.<br>![Luồng admin thêm sàn](flows/admin.svg)
// @tag.name System
// @tag.description Kiểm tra tình trạng dịch vụ và khóa công khai để xác minh token.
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

	"github.com/joho/godotenv"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/app"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/module"
)

func main() {
	if err := godotenv.Load(); err != nil {
		if err := godotenv.Load("../.env"); err != nil {
			log.Println("Warning: .env file not found, using system environment variables")
		}
	}

	m, err := module.New()
	if err != nil {
		log.Fatalf("Failed to initialize application: %v", err)
	}
	cfg := m.ServerConfig()
	log.Printf(" Swagger documentation available at: http://localhost%s/swagger/", cfg.Addr)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := app.Run(ctx, cfg, m); err != nil {
		log.Fatalf("auth-svc stopped: %v", err)
	}
	log.Println("Server shut down cleanly")
}
