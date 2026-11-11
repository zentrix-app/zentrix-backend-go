---
type: project
created: 2026-05-25
updated: 2026-11-01
---

# Project Conventions

## Git Workflow
- Không tự động commit git. User chủ động commit thủ công.
- Khi tạo branch cho thay đổi lớn: Đặt tên theo chuẩn `feature/[task-slug]` hoặc `fix/[bug-slug]`.

## Go Monorepo & Module Architecture
- **Root Module Prefix**: `github.com/zentrix-app/zentrix-backend-go`.
- **Submodules Mapping**: Khớp với đường dẫn vật lý:
  - `pkg/core` → `github.com/zentrix-app/zentrix-backend-go/pkg/core`
  - `services/auth-svc` → `github.com/zentrix-app/zentrix-backend-go/services/auth-svc`
  - `services/wallet-svc` → `github.com/zentrix-app/zentrix-backend-go/services/wallet-svc`
  - `services/broker-svc` → `github.com/zentrix-app/zentrix-backend-go/services/broker-svc`
  - `services/payout-svc` → `github.com/zentrix-app/zentrix-backend-go/services/payout-svc`
  - `services/notification-svc` → `github.com/zentrix-app/zentrix-backend-go/services/notification-svc`
  - `cmd/migrate` → `github.com/zentrix-app/zentrix-backend-go/cmd/migrate`
  - `migrations` → `github.com/zentrix-app/zentrix-backend-go/migrations`
  - `tools/broker-sim` → `github.com/zentrix-app/zentrix-backend-go/tools/broker-sim`
## Architecture & Code Structure
- **Flat Idiomatic Go**: Không dùng thư mục wrapper `domain/`. Cấu trúc chuẩn trong mỗi service:
  - `internal/entity/`: Các domain entity và business validation.
  - `internal/repository/`: Tầng truy xuất database / SQL.
  - `internal/http/`: Tầng HTTP transport (100% sử dụng Echo v4 trên cả 5 services). Đặt tên theo chuẩn `*Handler` (e.g. `AuthHandler`, `WalletHandler`, `BrokerHandler`) và gom nhóm qua struct `Handlers`. Tích hợp `echo-swagger` cho tài liệu OpenAPI và dùng `httptest.NewRecorder` + `e.ServeHTTP` cho handler tests.
  - `internal/middleware/`: Middleware xử lý cross-cutting concerns (Auth RS256 JWT, CORS, RateLimit, RequestID).
  - `module/module.go` (package công khai duy nhất của service): Manual DI rõ ràng, không dùng Wire. `module.New()` đọc config và wire toàn bộ dependency; kiểu `Module` implement `app.Module` của `pkg/core/app` (`Name`, `Mount`, `Start`, `Stop`) và có `ServerConfig()` cho lúc chạy riêng. Module khác chỉ được import package `module`, không bao giờ import `internal/` của service khác (compiler chặn).
  - `cmd/main.go`: chỉ gọi `module.New()` rồi `app.Run(ctx, m.ServerConfig(), m)`. `app.Run` dùng chung middleware (RequestID → metrics nếu có → Logger → ErrorLogger → Recover → Context), thứ tự tắt: drain HTTP → `Stop` module theo thứ tự ngược → huỷ context worker.
  - `internal/worker/`: Tầng background workers, Kafka consumers, và blockchain confirmation polling. Bộ poller Outbox chung nằm tại `pkg/core/database/outbox_worker.go`.
- **Database Access & Concurrency**: Native SQL với `pgx/v5` (`pgxpool.Pool`), `database.DBTX`, `database.ResolveExecutor`, và `database.WithinTransaction` context propagation. Tuyệt đối không dùng ORM (GORM đã bị loại bỏ hoàn toàn khỏi toàn bộ workspace).
- **Core Observability**: Tất cả microservices sử dụng trực tiếp `pkg/core/telemetry` để thu thập Prometheus metrics qua endpoint `/metrics`.

## Financial Calculations & Precision
- Định dạng dữ liệu tiền tệ: Cột database `NUMERIC(20,6)`.
- Quy chuẩn làm tròn: Làm tròn sàn 6 chữ số thập phân (`math.Floor(x * 1e6) / 1e6`). Không dùng float thông thường tính toán luỹ kế để tránh sai số dấu phẩy động.
- Quy tắc bảo toàn: Phần dư thập phân sau chia luôn dồn về cho bên chia (F0 hoặc F1) để tổng chi trả đúng bằng $P$.

## Transactional Outbox & Event Streaming
- **Transactional Outbox Pattern**: Mọi thao tác ghi nhận sự kiện nhạy cảm (yêu cầu rút tiền, đăng ký ví crypto, biến động số dư) phải ghi đồng thời vào bảng `outbox_messages` trong cùng một database transaction (`txCtx`).
- **Outbox Worker**: Poller chạy ngầm dùng truy vấn `SELECT ... FOR UPDATE SKIP LOCKED` để đọc và gửi sự kiện đến Kafka với bảo đảm at-least-once, zero event loss.
- **Apache Kafka KRaft**: Broker Kafka 3.9 chạy chế độ KRaft không ZooKeeper (`localhost:9094` host / `kafka:9092` internal).
  - `broker.rebate-events`: Sự kiện hoa hồng và thu hồi (TRADE & CLAWBACK) từ broker-svc sang wallet-svc (dùng chung 1 topic để bảo đảm FIFO partition ordering cho clawback).
  - `notification-events`: Sự kiện gửi email OTP và thông báo đến notification-svc.
  - `withdrawals-requested`: Sự kiện yêu cầu rút tiền mới sang payout-svc.
  - `withdrawals-status-updated`: Cập nhật trạng thái xử lý/on-chain của lệnh rút về wallet-svc.
## Database Migrations
- **Baseline + Incremental**: `migrations/000001_init.up.sql` là baseline 17 bảng và **không được sửa** sau khi đã chạy trên bất kỳ DB nào (runner so checksum → `checksum mismatch`). Mọi thay đổi schema sau đó thêm file mới `NNNNNN_<name>.up.sql` (ví dụ `000002_user_wallets_single_default.up.sql`), có bước dọn dữ liệu nếu cần.
- **Migration CLI**: Quản lý bằng module `cmd/migrate` độc lập, thực thi thông qua lệnh `make migrate` hoặc `make migrate-build`.

## Infrastructure & API Gateway
- **Docker Compose (`docker-compose.yml`)**:
  - Container prefix: `zentrix-*` (`zentrix-postgres`, `zentrix-redis`, `zentrix-kafka`, `zentrix-prometheus`, `zentrix-alertmanager`, `zentrix-kong`) trên bridge network `zentrix-net`.
  - Kong API Gateway v3.6: container `zentrix-kong`, port `8000:8000` (Proxy) và `8001:8001` (Admin API, DB-less mode).
  - PostgreSQL 16: container `zentrix-postgres`, port `5433:5432` (database: `zentrix`, user: `admin`, pass: `admin123`, tự động chạy script init tại `scripts/postgres/init-databases.sh`).
  - Redis 7: container `zentrix-redis`, port `6379:6379` (password: `redispass`).
  - Apache Kafka KRaft 3.9: container `zentrix-kafka`, port `9094:9094`.
  - Prometheus v2.51.0: container `zentrix-prometheus`, port `9090:9090` (scrape `/metrics` của cả 5 microservices).
  - Alertmanager v0.27.0: container `zentrix-alertmanager`, port `9093:9093`.
- **Kafka Contracts (`pkg/core/contracts`)**: Nguồn chân lý duy nhất cho toàn bộ Kafka events đa dịch vụ (`broker.rebate-events`, `withdrawals-requested`, `withdrawals-status-updated`, `notification-events`).
- **Prometheus Alerting**: Định nghĩa tập trung tại `monitoring/prometheus/production-alerts.yml` (ServiceUnavailable, ServiceHighErrorRate, ServiceHighLatencyP99, OutboxWorkerLag, KafkaConsumerLag, PayoutConfirmations). Regex job filter chuẩn hóa theo `zentrix-.+|.*-svc`.
- **Kong API Gateway (`infra/kongs/kong.yml`)**: Cổng 8000 định tuyến và xác thực:
  - Route `/api/v1/auth/admin/login`: Rate limit chặt chẽ theo IP (5 req/min, 30 req/hr) chống brute-force 2FA.
  - Route `/api/v1/brokers/webhooks`: Xác thực qua HMAC-SHA256 signature header, không qua JWT, giới hạn payload 10MB.
  - Các route protected khác: Bắt buộc RS256 JWT access token từ auth-svc.
- **Broker Simulator (`tools/broker-sim`)**: Giả lập sàn đối tác trên cổng 9100 phục vụ test OIDC SSO, webhook events HMAC và sao kê daily.
