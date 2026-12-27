// @title Zentrix Wallet & Affiliate Service API
// @version 1.0
// @description Microservice Quản lý Sổ cái, Cây Affiliate F0/F1/F2, Giao kèo hoa hồng R1/R2 và Rút tiền BEP-20.
// @BasePath /api/v1/wallet
// @tag.name Trades
// @tag.description Nhận lệnh đã đóng từ sàn, chia hoa hồng R1/R2, thu hồi hoa hồng và tra cứu lệnh.<br>![Luồng chia và thu hồi hoa hồng](flows/trades.svg)
// @tag.name Settlements
// @tag.description Kỳ đối soát: ghi nhận tiền sàn trả và chuyển hoa hồng từ chờ đối soát sang khả dụng.<br>![Luồng đối soát với sàn](flows/settlements.svg)
// @tag.name Withdrawals
// @tag.description Rút USDT mạng BEP-20: tạo lệnh, duyệt, chi trả trên chain và xử lý lệnh cần kiểm tra.<br>![Luồng rút tiền](flows/withdrawals.svg)
// @tag.name Auto Withdraw
// @tag.description Cài đặt rút tự động khi số dư khả dụng đạt ngưỡng.<br>![Luồng rút tự động](flows/auto-withdraw.svg)
// @tag.name Wallet
// @tag.description Số dư, sổ cái của thành viên và ví nhận tiền được xác nhận bằng OTP.<br>![Luồng đăng ký ví nhận tiền](flows/wallet.svg)
// @tag.name Wallet Admin
// @tag.description Admin khóa, mở khóa, điều chỉnh số dư và xem sổ cái của ví.<br>![Luồng khóa và điều chỉnh ví](flows/wallet-admin.svg)
// @tag.name Tree & Referrals
// @tag.description Cây F0, F1, F2: tạo F0, nhập mã giới thiệu, chuyển nhánh và thay F0.<br>![Luồng xây cây giới thiệu](flows/tree-referrals.svg)
// @tag.name Agreements
// @tag.description Tỷ lệ hoa hồng R1 (F0 trả F1) và R2 (F1 trả F2), có lịch sử theo thời gian hiệu lực.<br>![Luồng đặt tỷ lệ hoa hồng](flows/agreements.svg)
// @tag.name Members
// @tag.description Admin tạm khóa và mở khóa thành viên.<br>![Luồng khóa và mở khóa thành viên](flows/members.svg)
// @tag.name Ingest Failures
// @tag.description Chạy lại hoặc bỏ qua dữ liệu sàn bị từ chối.<br>![Luồng xử lý dữ liệu bị từ chối](flows/ingest-failures.svg)
// @tag.name Analytics
// @tag.description Số liệu tổng quan về khối lượng, hoa hồng và tuyến dưới.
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
