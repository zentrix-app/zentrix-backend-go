# Zentrix Backend Go (Microservices Platform Core)

## 🏛️ Kiến Trúc Hệ Thống (System Topology)

```mermaid
flowchart TD
    Client["Client / Frontend / Third-Party"] -->|HTTP / REST| Kong["Kong API Gateway (:8000)"]
    
    subgraph Services ["Microservices Layer"]
        Kong -->|/api/v1/auth| AuthSvc["Auth Service (:8080)<br/><i>User, RBAC, JWT</i>"]
        Kong -->|/api/v1/wallet| WalletSvc["Wallet Service (:8081)<br/><i>Ledger, Binance, Audit</i>"]
    end

    subgraph Core ["Shared Platform Core"]
        PkgCore["pkg/core<br/><i>Logger, DB, Redis, Middleware, Security, Telemetry</i>"]
    end

    AuthSvc -.-> PkgCore
    WalletSvc -.-> PkgCore

    subgraph Infra ["Local Infrastructure (Docker)"]
        Postgres[("PostgreSQL 16 (:5433)<br/>DB: auth-service")]
        Redis[("Redis 7 (:6379)")]
        Kafka[("Apache Kafka KRaft (:9094)")]
    end

    AuthSvc --> Postgres
    AuthSvc --> Redis
    WalletSvc --> Postgres
    WalletSvc --> Redis
    WalletSvc --> Kafka
```

---

## 📁 Cấu Trúc Thư Mục (Monorepo Layout)

```text
zentrix-backend-go/
├── go.work                # Quản lý liên kết 3 Go modules độc lập
├── Makefile               # Bộ lệnh tự động hóa build, lint, infra, DI
├── docker-compose.yml     # Khởi tạo Postgres, Redis, Kafka KRaft
├── infra/
│   └── kongs/             # Cấu hình định tuyến & plugin của Kong Gateway
├── pkg/
│   └── core/              # Module dùng chung (go-core)
│       ├── database/      # GORM connection pool & Migration engine
│       ├── logger/        # Zap logger + Lumberjack log rotation
│       ├── middleware/    # Fiber middlewares: RequestID, Logger, Context
│       ├── redis/         # Redis connection pool & Helper caching
│       ├── response/      # Envelope phản hồi JSON chuẩn RESTful
│       ├── security/      # AES-256 cipher, JWTManager, Bcrypt hasher
│       └── telemetry/     # Prometheus metrics collector (/metrics)
└── services/
    ├── auth-svc/          # Microservice Quản lý Định danh & Tài khoản
    │   ├── cmd/main.go    # Entrypoint service (:8080)
    │   ├── configs/       # Cấu hình đa môi trường (dev, k8s, prod)
    │   └── internal/      # Clean Architecture: controller, service, domain, di
    └── wallet-svc/        # Microservice Quản lý Ví, Đối soát & Binance
        ├── cmd/main.go    # Entrypoint service (:8081)
        ├── configs/       # Cấu hình ví & tích hợp sàn Binance
        └── internal/      # Domain tài chính, sổ cái, reconciliation
```

---

## 🚀 5-Minute Onboarding (Chạy Dự Án Trong 5 Phút)

### 1. Yêu cầu môi trường
- **Go**: Phiên bản `>= 1.26` (Khuyến nghị `Go 1.27+`)
- **Docker & Docker Compose**: Để khởi chạy database và message broker
- **Make**: Tiện ích chạy lệnh tự động

### 2. Khởi động hạ tầng Local (Docker)
Chạy một lệnh duy nhất để khởi động PostgreSQL, Redis và Kafka:
```bash
make run-infra
```
> Database `auth-service` sẽ tự động được tạo trên cổng `localhost:5433`.

### 3. Khởi chạy các Microservices
Mở 2 cửa sổ terminal riêng biệt:

- **Terminal 1 - Khởi chạy `auth-svc`**:
  ```bash
  make run-auth
  # Service khởi động tại: http://localhost:8080
  ```
  *(Khi khởi động lần đầu, hệ thống sẽ tự động chạy SQL Migration và tự động seed tài khoản demo)*.

- **Terminal 2 - Khởi chạy `wallet-svc`**:
  ```bash
  make run-wallet
  # Service khởi động tại: http://localhost:8081
  ```

---

## 🧪 Kiểm Tra Hoạt Động (Smoke Test)

### 1. Kiểm tra Health Check & Metrics
```bash
# Kiểm tra Auth Service
curl http://localhost:8080/health
curl http://localhost:8080/metrics

# Kiểm tra Wallet Service
curl http://localhost:8081/health
curl http://localhost:8081/metrics
```

### 2. Test Đăng nhập bằng Tài khoản Demo Seed sẵn
Hệ thống đã tự động tạo tài khoản kiểm thử khi khởi động:
- **Email**: `demo@example.com`
- **Password**: `Demo@123`

```bash
# Gọi API đăng nhập để nhận Access Token & Refresh Token
curl -X POST http://localhost:8080/api/v1/auth/login \
  -H "Content-Type: application/json" \
  -d '{
    "email": "demo@example.com",
    "password": "Demo@123"
  }'
```

```bash
# Gọi API lấy profile (thay <ACCESS_TOKEN> bằng token nhận được ở trên)
curl -X GET http://localhost:8080/api/v1/auth/me \
  -H "Authorization: Bearer <ACCESS_TOKEN>"
```

---

## 🗺️ Bảng Tham Chiếu Cổng & Thông Tin Kết Nối (Service Matrix)

| Thành phần | Cổng Host | Cổng Container | Tài khoản mặc định | Mục đích |
| :--- | :--- | :--- | :--- | :--- |
| **PostgreSQL 16** | `5433` | `5432` | `admin` / `admin123` (DB: `auth-service`) | Cơ sở dữ liệu chính |
| **Redis 7** | `6379` | `6379` | Password: `redispass` | Cache session & rate limit |
| **Kafka KRaft** | `9094` | `9092` | *(Không mật khẩu)* | Event streaming / Message bus |
| **Kong Gateway** | `8000` | `8000` | *(Tùy cấu hình kong.yml)* | API Gateway định tuyến |
| **auth-svc** | `8080` | `8080` | Endpoint: `/api/v1/auth/*` | Định danh, JWT & người dùng |
| **wallet-svc** | `8081` | `8081` | Endpoint: `/api/v1/wallet/*` | Quản lý ví, ledger, đối soát |

---

## 🛠️ Lệnh Phát Triển Thường Dùng (Makefile Cheat Sheet)

| Lệnh | Ý nghĩa & Mô tả |
| :--- | :--- |
| `make run-infra` | Khởi chạy Docker containers cho PostgreSQL, Redis, Kafka ở chế độ chạy ngầm (`-d`). |
| `make stop-infra` | Tắt và dừng toàn bộ containers hạ tầng local. |
| `make run-auth` | Khởi chạy trực tiếp `services/auth-svc` trên cổng `8080`. |
| `make run-wallet` | Khởi chạy trực tiếp `services/wallet-svc` trên cổng `8081`. |
| `make build` | Biên dịch toàn bộ các microservices ra nhị phân tại thư mục `bin/`. |
| `make lint` | Chạy `go vet` kiểm tra lỗi cú pháp và type safety trên toàn bộ workspace. |
| `make wire` | Sinh lại mã Dependency Injection cho `auth-svc` (`internal/di/wire_gen.go`). |
| `make tidy` | Tự động đồng bộ và dọn dẹp `go.mod`, `go.sum` của cả 3 modules. |
| `make clean` | Dọn dẹp thư mục chứa file build (`bin/`). |

---

## 📐 Quy Ước Phát Triển (Development Conventions)

1. **Kiến Trúc Go Tinh Gọn (Idiomatic Clean Architecture):**
   - **Controller** (`internal/controller`): Tiếp nhận HTTP request, parse body, gọi Service, trả về response envelope qua `pkg/core/response`. Không đặt logic nghiệp vụ ở Controller.
   - **Service** (`internal/service`): Chứa toàn bộ business logic. Nhận interface Repository và các helper core.
   - **Domain Repository** (`internal/domain/repository`): Thao tác với cơ sở dữ liệu qua GORM. Trả về Domain Entity hoặc Domain Error.
2. **Nguyên Tắc Dùng Chung Core (`pkg/core`):**
   - Không tự viết lại logger, mã hóa JWT, hash mật khẩu, hoặc middleware wrapper. Luôn tái sử dụng các package đã được kiểm định từ `pkg/core`.
---

## ❓ Câu Hỏi Thường Gặp & Xử Lý Sự Cố (FAQ)

<details>
<summary><b>1. Lỗi xung đột cổng 5433 hoặc 6379 khi chạy <code>make run-infra</code>?</b></summary>
Kiểm tra xem máy bạn có đang chạy service PostgreSQL hoặc Redis local nào khác không bằng lệnh:
<code>sudo lsof -i :5433</code> hoặc <code>docker ps</code>. Bạn có thể tắt service cũ hoặc đổi cổng ánh xạ trong <code>docker-compose.yml</code>.
</details>

<details>
<summary><b>2. Khi nào cần chạy <code>make wire</code>?</b></summary>
Khi bạn thêm mới một Repository, Service hoặc Controller vào <code>services/auth-svc/internal/di/providers.go</code>, hãy chạy <code>make wire</code> để Google Wire tự động cập nhật lại file <code>wire_gen.go</code>.
</details>

<details>
<summary><b>3. Thêm một microservice mới vào Monorepo như thế nào?</b></summary>
Tạo thư mục trong <code>services/ten-svc-moi</code>, khởi tạo <code>go mod init</code>, sau đó đăng ký service vào workspace ở file root bằng lệnh: <code>go work use ./services/ten-svc-moi</code>.
</details>
