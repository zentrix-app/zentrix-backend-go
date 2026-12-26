// @title Zentrix Notification & Alert Service API
// @version 1.0
// @description Microservice Gửi OTP Email, Biên lai rút tiền on-chain & Alert cảnh báo cho hệ thống Zentrix Affiliate.
// @BasePath /api/v1
// @tag.name Notifications
// @tag.description Hộp thư trong ứng dụng và tùy chọn nhận email của thành viên, cùng công cụ gửi thử cho admin.<br>![Luồng thông báo](flows/notifications.svg)
// @tag.name Email Admin
// @tag.description Super admin sửa nội dung email, người gửi và xem lịch sử gửi.<br>![Luồng quản trị email](flows/email-admin.svg)
// @tag.name Service
// @tag.description API cho máy chủ của sàn lấy mẫu email đăng nhập và báo kết quả gửi, dùng EMAIL_SERVICE_TOKEN.<br>![Luồng email của sàn](flows/service.svg)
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
