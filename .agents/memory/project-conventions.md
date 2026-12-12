---
type: project
created: 2026-05-25
updated: 2026-12-12
---

# Project Conventions

## Git Workflow
- Cho phép AI auto commit và phát triển trực tiếp trên nhánh `dev` cho đến khi có yêu cầu mới từ user (xem `user-preferences.md`).
- Khi tách nhánh riêng (khi được yêu cầu): Đặt tên theo chuẩn `feature/[task-slug]` hoặc `fix/[bug-slug]`.

## Go Monorepo & Module Architecture
- **Root Module Prefix**: `github.com/zentrix-app/zentrix-backend-go`.
- **Submodules Mapping**: Gồm 8 modules vật lý trong `go.work` (`broker-svc` và `tools/broker-sim` đã tách sang repo `zentrix-broker` độc lập):
  - `cmd/server` → `github.com/zentrix-app/zentrix-backend-go/cmd/server` (Unified Monoservice :8080)
  - `pkg/core` → `github.com/zentrix-app/zentrix-backend-go/pkg/core`
  - `services/auth-svc` → `github.com/zentrix-app/zentrix-backend-go/services/auth-svc`
  - `services/wallet-svc` → `github.com/zentrix-app/zentrix-backend-go/services/wallet-svc`
  - `services/payout-svc` → `github.com/zentrix-app/zentrix-backend-go/services/payout-svc`
  - `services/notification-svc` → `github.com/zentrix-app/zentrix-backend-go/services/notification-svc`
  - `cmd/migrate` → `github.com/zentrix-app/zentrix-backend-go/cmd/migrate`
  - `migrations` → `github.com/zentrix-app/zentrix-backend-go/migrations`
## Architecture & Code Structure
- **Modular Monolith Monoservice**: Kiến trúc chính thức vận hành trên môi trường production và phát triển chuẩn là Monoservice `cmd/server` (`bin/zentrix-server`) lưu trữ 4 module nghiệp vụ (`auth`, `wallet`, `payout`, `notification`) trên cổng duy nhất `:8080`, chia sẻ chung connection pool PostgreSQL (`pgxpool.Pool`) và In-memory EventBus (`messaging.MemoryBus`).
- **Flat Idiomatic Go**: Không dùng thư mục wrapper `domain/`. Cấu trúc chuẩn trong mỗi service:
  - `internal/entity/`: Các domain entity và business validation.
  - `internal/repository/`: Tầng truy xuất database / SQL.
  - `internal/http/`: Tầng HTTP transport (100% sử dụng Echo v4 trên cả 4 services). Đặt tên theo chuẩn `*Handler` (e.g. `AuthHandler`, `WalletHandler`, `PayoutHandler`) và gom nhóm qua struct `Handlers`. Tích hợp `echo-swagger` cho tài liệu OpenAPI (mỗi service mount `/swagger/<service-name>/*`, `cmd/server` mount `/swagger/index.html` có `SwaggerBasicAuth`) và dùng `httptest.NewRecorder` + `e.ServeHTTP` cho handler tests.
  - `internal/middleware/`: Middleware xử lý cross-cutting concerns (Auth RS256 JWT, CORS, RateLimit, RequestID).
  - `module/module.go` (package công khai duy nhất của service): Manual DI rõ ràng, không dùng Wire. `module.New()` đọc config và wire toàn bộ dependency; kiểu `Module` implement `app.Module` của `pkg/core/app` (`Name`, `Mount`, `Start`, `Stop`) và có `ServerConfig()` cho lúc chạy riêng. Module khác chỉ được import package `module`, không bao giờ import `internal/` của service khác (compiler chặn).
  - `cmd/main.go` (từng service): Entrypoint chạy độc lập từng module (phục vụ mục đích debug / module isolation trong dev). Chỉ gọi `module.New()` rồi `app.Run(ctx, m.ServerConfig(), m)`. Thứ tự tắt: drain HTTP → `Stop` module theo thứ tự ngược → huỷ context worker.
  - `internal/worker/`: Tầng background workers, In-memory EventBus subscribers, và blockchain confirmation polling. Bộ poller Outbox chung nằm tại `pkg/core/database/outbox_worker.go`.
- **Database Access & Concurrency**: Native SQL với `pgx/v5` (`pgxpool.Pool`), `database.DBTX`, `database.ResolveExecutor`, và `database.WithinTransaction` context propagation. Tuyệt đối không dùng ORM (GORM đã bị loại bỏ hoàn toàn khỏi toàn bộ workspace).
- **Core Observability**: Thu thập Prometheus metrics trực tiếp qua endpoint `:8080/metrics` (hoặc `/metrics` riêng biệt khi chạy debug từng service).

## Financial Calculations & Precision
- Định dạng dữ liệu tiền tệ: Cột database `NUMERIC(20,6)`.
- Quy chuẩn làm tròn: Làm tròn sàn 6 chữ số thập phân (`math.Floor(x * 1e6) / 1e6`). Không dùng float thông thường tính toán luỹ kế để tránh sai số dấu phẩy động.
- Quy tắc bảo toàn: Phần dư thập phân sau chia luôn dồn về cho bên chia (F0 hoặc F1) để tổng chi trả đúng bằng $P$.

## Transactional Outbox & In-Process Event Bus (Zero Kafka)
- **Transactional Outbox Pattern**: Mọi thao tác ghi nhận sự kiện nhạy cảm (yêu cầu rút tiền, đăng ký ví crypto, biến động số dư) phải ghi đồng thời vào bảng `outbox_messages` trong cùng một database transaction (`txCtx`).
- **Outbox Worker**: Poller chạy ngầm dùng truy vấn `SELECT ... FOR UPDATE SKIP LOCKED` để đọc và dispatch sự kiện trực tiếp vào In-memory EventBus (`messaging.MemoryBus`) in-process với bảo đảm at-least-once, zero event loss và zero network latency overhead.
- **Event Contracts (`pkg/core/contracts`)**: Nguồn chân lý duy nhất cho toàn bộ payload event:
  - `broker.rebate-events`: Sự kiện hoa hồng và thu hồi (TRADE & CLAWBACK) từ broker sang wallet.
  - `notification-events`: Sự kiện gửi email OTP và thông báo đến notification.
  - `withdrawals-requested`: Sự kiện yêu cầu rút tiền mới sang payout.
  - `withdrawals-status-updated`: Cập nhật trạng thái xử lý/on-chain của lệnh rút về wallet.
## Database Migrations
- **Baseline + Incremental Migrations (18 Tables Total)**: `migrations/000001_init.up.sql` là baseline đóng băng gồm 17 bảng dữ liệu (checksummed runner), và `migrations/000002_user_notifications.up.sql` bổ sung bảng thứ 18 (`user_notifications` cho In-App Inbox).
- **Migration CLI**: Quản lý bằng module `cmd/migrate` độc lập, thực thi thông qua lệnh `make migrate` hoặc `make migrate-build`.

## Infrastructure & Ingress Gateway
- **Docker Compose (`docker-compose.yml`)**:
  - Container prefix: `zentrix-*` (`zentrix-server-blue`/`zentrix-server-green`, `zentrix-migrate`, `zentrix-postgres`, `zentrix-redis`, `zentrix-ingress`, `zentrix-cloudflared`, `zentrix-prometheus`, `zentrix-alertmanager`) trên bridge network `zentrix-net`. Hoàn toàn loại bỏ Kafka và Kong (tiết kiệm ~1.8GB RAM VPS).
  - Khởi chạy trọn gói 1 lệnh: `make compose-up` (hoặc `docker compose --profile local up -d`).
  - Init Container: `zentrix-migrate` tự động áp dụng các file migration trước khi `zentrix-server` khởi động.
  - Monoservice Container: `zentrix-server` chạy `Dockerfile` (`target: runner`, non-root user `zentrix:10001`, stripped binary, healthcheck `/health`).
  - Nginx Ingress Gateway: container `zentrix-ingress`, port `127.0.0.1:8000:8000` (Reverse Proxy, Leaky Bucket Rate Limiting, X-Request-ID, Real-IP resolution).
  - PostgreSQL 16: container `zentrix-postgres`, port `5433:5432` (database: `zentrix`, user: `admin`, pass: `admin123`, tự động chạy script init tại `scripts/postgres/init-databases.sh`).
  - Redis 7: container `zentrix-redis`, port `6379:6379` (password: `redispass`).
  - Prometheus v2.51.0: container `zentrix-prometheus`, port `9090:9090` (scrape `server:8080/metrics`).
  - Alertmanager v0.27.0: container `zentrix-alertmanager`, port `9093:9093`.
  - Cloudflare Tunnel (`zentrix-cloudflared`): Origin protection và bảo vệ chống tấn công DDoS trực diện.
- **Prometheus Alerting**: Định nghĩa tập trung tại `monitoring/prometheus/production-alerts.yml` (ServiceUnavailable, ServiceHighErrorRate, ServiceHighLatencyP99, OutboxBacklogHigh, GoroutineLeakSuspected, NegativeWalletBalanceDetected).
- **Ingress Gateway Routing (`infra/nginx/nginx.conf`)**: Cổng 8000 định tuyến và áp dụng rate limiting:
  - Route `/api/v1/auth/admin/login`: Rate limit nghiêm ngặt theo IP (5 req/min, burst 2) chống brute-force 2FA.
  - Route `/api/v1/auth/(login|sso/authorize|sso/callback|token/refresh)`: 20 req/min, burst 5.
  - Route `/api/v1/wallet/(withdrawals|payout-wallets)`: 10 req/min, burst 3.
  - Các route `/api/v1/` khác (bao gồm `/api/v1/wallet/trades/ingest` và `/api/v1/wallet/trades/clawback` từ `zentrix-broker`): 120 req/min, burst 20, xác thực RS256 JWT.
