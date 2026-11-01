# Zentrix Backend Go (Affiliate & Multi-Tenant Broker Core)

Nền tảng backend microservices viết bằng Go phục vụ mạng lưới affiliate đa tầng (F0/F1/F2) cho các sàn forex (Exness, XM...), tích hợp sổ cái hoa hồng (Ledger), phân quyền Tenant SSO và hệ thống rút tiền tiền mã hóa EVM (BEP-20).

---

## 📑 Mục Lục
1. [🏛️ Kiến Trúc Hệ Thống (System Topology)](#️-kiến-trúc-hệ-thống-system-topology)
2. [📁 Cấu Trúc Monorepo (Directory Layout)](#-cấu-trúc-monorepo-directory-layout)
3. [🚀 Khởi Động Nhanh Trong 5 Phút (Quickstart)](#-khởi-động-nhanh-trong-5-phút-quickstart)
4. [🗺️ Bảng Tham Chiếu Cổng & Cấu Hình (Service Matrix)](#️-bảng-tham-chiếu-cổng--cấu-hình-service-matrix)
5. [🧪 Kiểm Thử Từng Dịch Vụ (Service-by-Service Sanity Check)](#-kiểm-thử-từng-dịch-vụ-service-by-service-sanity-check)
   - [5.1. Auth Service (`auth-svc`)](#51-auth-service-auth-svc)
   - [5.2. Wallet Service (`wallet-svc`)](#52-wallet-service-wallet-svc)
6. [📚 Tài Liệu Đặc Tả & Cơ Sở Dữ Liệu (Deep Links)](#-tài-liệu-đặc-tả--cơ-sở-dữ-liệu-deep-links)
7. [🛠️ Lệnh Phát Triển Thường Dùng (Makefile Cheat Sheet)](#️-lệnh-phát-triển-thường-dùng-makefile-cheat-sheet)
8. [❓ Xử Lý Sự Cố Thường Gặp (Troubleshooting)](#-xử-lý-sự-cố-thường-gặp-troubleshooting)

---

## 🏛️ Kiến Trúc Hệ Thống (System Topology)

```mermaid
flowchart TD
    Client["Client / Frontend / Broker SSO"] -->|HTTP / REST| Kong["Kong API Gateway (:8000)"]
    
    subgraph Services ["Tầng Dịch Vụ Microservices"]
        Kong -->|/api/v1/auth/*| AuthSvc["Auth Service (:8080)<br/><i>Tenant SSO, Admin 2FA, JWT Manager</i>"]
        Kong -->|/api/v1/wallet/*| WalletSvc["Wallet Service (:8081)<br/><i>Tree F0-F2, R1/R2, Ledger, BEP-20 Payout</i>"]
    end

    subgraph Core ["Module Dùng Chung (go-core)"]
        PkgCore["pkg/core<br/><i>Logger, Native SQL (pgxpool), Redis, Security, Telemetry, Messaging</i>"]
    end

    AuthSvc -.-> PkgCore
    WalletSvc -.-> PkgCore

    subgraph Infra ["Hạ Tầng Local (Docker Compose)"]
        Postgres[("PostgreSQL 16 (:5433)<br/>Database: auth-service")]
        Redis[("Redis 7 (:6379)<br/>Session & Caching")]
        Kafka[("Apache Kafka KRaft (:9094)<br/>Transactional Outbox & Events")]
    end

    AuthSvc --> Postgres
    AuthSvc --> Redis
    WalletSvc --> Postgres
    WalletSvc --> Redis
    WalletSvc --> Kafka
```

---

## 📁 Cấu Trúc Monorepo (Directory Layout)

```text
zentrix-backend-go/
├── go.work                # Quản lý liên kết 9 Go modules độc lập (Go 1.27.2+)
├── Makefile               # Bộ lệnh tự động hóa: test, build, lint, tidy, infra
├── docker-compose.yml     # Khởi tạo hạ tầng: PostgreSQL 16, Redis 7, Kafka KRaft
├── docs/                  # Tài liệu đặc tả chuẩn (Single Source of Truth)
│   ├── business/          # user-spec.md (Quy tắc cây 3 tầng, hoa hồng, ví, rút)
│   └── database/          # schema.md, erd.drawio (Thiết kế 17 bảng, ràng buộc & kiểu dữ liệu)
├── cmd/
│   └── migrate/           # CLI migration độc lập (make migrate)
├── migrations/            # Toàn bộ SQL migrations tập trung (.up.sql)
├── infra/
│   └── kongs/             # kong.yml (Cấu hình định tuyến Gateway & xác thực JWT)
├── pkg/
│   └── core/              # Module dùng chung (github.com/zentrix-app/zentrix-backend-go/pkg/core)
│       ├── database/      # pgxpool connection pool & Transactional Outbox engine
│       ├── logger/        # Zap structured logger + log rotation (Lumberjack)
│       ├── messaging/     # Kafka producer/consumer client
│       ├── middleware/    # Echo middlewares: RequestID, Logger, Context
│       ├── redis/         # Redis connection pool & Caching helper
│       ├── response/      # Chuẩn hóa JSON Response Envelope (Success, Error, BadRequest)
│       ├── security/      # AES-256 cipher, JWTManager (HMAC-SHA256), Bcrypt hasher
│       └── telemetry/     # Prometheus metrics collector (/metrics)
└── services/
    ├── auth-svc/          # Microservice Quản lý Định danh & Phân quyền (:8080)
    │   ├── cmd/main.go    # Entrypoint service
    │   ├── configs/       # Cấu hình YAML cho local dev (config.yaml)
    │   ├── docs/          # Tài liệu Swagger UI sinh tự động (swagger.json, docs.go)
    │   └── internal/      # config, const, di, dto, entity, http, middleware, repository, service, sso
    ├── wallet-svc/        # Microservice Quản lý Cây, Hoa hồng, Ví & Rút tiền (:8081)
    │   ├── cmd/main.go    # Entrypoint service
    │   ├── configs/       # Cấu hình YAML cho local dev (config.yaml)
    │   ├── docs/          # Tài liệu Swagger UI sinh tự động (swagger.json, docs.go)
    │   └── internal/      # config, di, dto, entity, http, middleware, repository, service, worker
    ├── broker-svc/        # Microservice Ingestion & Adapter tiếp nhận báo cáo sàn (:8082)
    │   ├── cmd/main.go    # Entrypoint service
    │   ├── configs/       # Cấu hình YAML cho local dev (config.yaml)
    │   ├── docs/          # Tài liệu Swagger UI sinh tự động (swagger.json, docs.go)
    │   └── internal/      # config, entity, http, parser (CSV MT4/MT5), repository, service
    ├── payout-svc/        # Microservice Quản lý Hot Wallet, Ký lệnh rút BEP-20 USDT (:8083)
    │   ├── cmd/main.go    # Entrypoint service
    │   ├── configs/       # Cấu hình YAML cho local dev (config.yaml)
    │   ├── docs/          # Tài liệu Swagger UI sinh tự động (swagger.json, docs.go)
    │   └── internal/      # blockchain (EVM/BSC), config, entity, http, repository, service, worker (15 block confirmations)
    └── notification-svc/  # Microservice Gửi OTP Email, Biên lai rút tiền & Alert (:8084)
        ├── cmd/main.go    # Entrypoint service
        ├── configs/       # Cấu hình YAML cho local dev (config.yaml)
        ├── docs/          # Tài liệu Swagger UI sinh tự động (swagger.json, docs.go)
        └── internal/      # config, entity, http, service (SMTP/Mailjet/Mock), template, worker
```

---

## 🚀 Khởi Động Nhanh Trong 5 Phút (Quickstart)

### 1. Yêu cầu môi trường
- **Go**: Phiên bản `>= 1.26` (Khuyến nghị `1.27.2+`).
- **Docker & Docker Compose**: Để chạy hạ tầng PostgreSQL, Redis, Kafka.
- **Make**: Tiện ích chạy lệnh tự động.

### 2. Khởi động hạ tầng Docker
Chạy lệnh sau tại thư mục gốc để khởi chạy Postgres, Redis và Kafka ở chế độ chạy ngầm:
```bash
make run-infra
```
> PostgreSQL lắng nghe tại cổng `localhost:5433` (DB: `auth-service`, user: `admin`, pass: `admin123`).

### 3. Khởi chạy các Microservices
Mở 2 cửa sổ terminal riêng biệt:

- **Khóa JWT và biến môi trường bắt buộc**: token ký bằng **RS256**. Chỉ auth-svc giữ private key; wallet-svc và Kong chỉ có public key nên chỉ verify được, không ký được.
  ```bash
  make jwt-keys                                                      # tạo .keys/jwt_private.pem + jwt_public.pem (đã gitignore)
  export AUTH_JWT_PRIVATE_KEY_FILE=$(pwd)/.keys/jwt_private.pem      # auth-svc
  export AUTH_JWT_PUBLIC_KEY_FILE=$(pwd)/.keys/jwt_public.pem        # wallet-svc
  export DATA_ENCRYPTION_KEY=$(openssl rand -base64 32)              # bắt buộc ở production
  ```
  > payout-svc, notification-svc và broker-svc cũng cần `AUTH_JWT_PUBLIC_KEY_FILE`: mọi API của chúng (trừ `/health` và webhook của sàn) **chỉ nhận token admin**.
  > Làm mới token: `POST /api/v1/auth/token/refresh` với `{"refresh_token": "..."}` (user hoặc admin). Mỗi lần refresh, trạng thái user/membership/tenant và role F0/F1/F2 được đọc lại từ DB.
  > Access token của user gắn với **một** tenant: claim `user_id`, `tenant_id`, `tenant_user_id`, `role`. `role` chỉ là ảnh chụp lúc đăng nhập (F2 chưa liên kết thành F1 sau khi nhập mã F0), nên phân quyền luôn đọc DB. wallet-svc từ chối mọi request nhắc tới tenant hoặc tenant user không phải của token.

- **Terminal 1 - Khởi chạy `auth-svc`**:
  ```bash
  make run-auth
  # Service khởi động tại: http://localhost:8080
  # Migration SQL tự động chạy khi khởi động lần đầu
  ```

- **Terminal 2 - Khởi chạy `wallet-svc`**:
  ```bash
  make run-wallet
  # Service khởi động tại: http://localhost:8081
  ```

---

## 🗺️ Bảng Tham Chiếu Cổng & Cấu Hình (Service Matrix)

| Thành phần | Cổng Host | Cổng Container | Cơ chế Cấu hình / Tài khoản mặc định | Mục đích |
| :--- | :--- | :--- | :--- | :--- |
| **PostgreSQL 16** | `5433` | `5432` | `admin` / `admin123` (DB: `auth-service`) | Lưu trữ cơ sở dữ liệu quan hệ |
| **Redis 7** | `6379` | `6379` | Password: `redispass` | Cache session, rate limiting |
| **Kafka KRaft** | `9094` | `9092` | Chế độ KRaft không ZooKeeper | Transactional Outbox & Event Streaming |
| **Kong Gateway** | `8000` | `8000` | `infra/kongs/kong.yml` | API Gateway định tuyến và xác thực JWT |
| **auth-svc** | `8080` | `8080` | File YAML `services/auth-svc/configs/config.yaml` (buffer: 16KB) | Định danh User (SSO) & Quản trị viên (Admin) |
| **wallet-svc** | `8081` | `8081` | File YAML `services/wallet-svc/configs/config.yaml` (buffer: 16KB) | Quản lý cây, chia hoa hồng, ví & rút tiền |
| **broker-svc** | `8082` | `8082` | File YAML `services/broker-svc/configs/config.yaml` (buffer: 16KB) | Ingestion Webhook/CSV từ Exness, XM, phân giải MT4/MT5 |
| **payout-svc** | `8083` | `8083` | File YAML `services/payout-svc/configs/config.yaml` (buffer: 16KB) | Ký giao dịch USDT BEP-20 ví nóng, xác nhận 15 block |
| **notification-svc** | `8084` | `8084` | File YAML `services/notification-svc/configs/config.yaml` (buffer: 16KB) | Gửi Email OTP kích hoạt ví, biên lai rút tiền & Alert Admin |

---

## 🧪 Kiểm Thử Từng Dịch Vụ (Service-by-Service Sanity Check)

### 5.1. Auth Service (`auth-svc`)

> 📖 **Swagger UI Trực Quan**: Mở trình duyệt tại [http://localhost:8080/swagger/](http://localhost:8080/swagger/) để tra cứu schema và test trực tiếp các endpoint xác thực.

Hệ thống phân định rõ 2 phương thức xác thực theo [`docs/business/user-spec.md`](docs/business/user-spec.md):
- **User (Trader / IB)**: Đăng nhập hoàn toàn qua **Broker SSO** (không có mật khẩu).
- **Admin**: Đăng nhập nội bộ qua Email + Mật khẩu (Bcrypt) + Mã 2FA TOTP.

#### a. Kiểm tra Health & Metrics
```bash
curl http://localhost:8080/health
curl http://localhost:8080/metrics
```

#### b. Đăng nhập Trader / IB qua Broker SSO (OIDC Authorization Code + PKCE)
Danh tính user **chỉ** lấy từ `id_token` đã được verify (chữ ký JWKS của sàn, `iss` = `tenants.sso_issuer`, `aud` = `tenants.sso_client_id`, hạn dùng, `nonce`). User được nhận diện theo cặp `(tenant, sub)` = `tenant_users.external_user_uuid`, không theo email. Lần đầu đăng nhập ở một sàn, hệ thống tạo một F2 chưa liên kết.

Bước 1: frontend xin URL đăng nhập. `redirect_uri` phải nằm trong `auth.sso.allowedRedirectURIs` (hoặc `AUTH_SSO_REDIRECT_URIS`):
```bash
curl -X POST http://localhost:8080/api/v1/auth/sso/authorize \
  -H "Content-Type: application/json" \
  -d '{"tenant_code": "exness", "redirect_uri": "http://localhost:3000/auth/sso/callback"}'
```
> Trả về `authorization_url` và `login_ticket` (đã mã hóa, chứa state, nonce và PKCE verifier, hết hạn sau 10 phút). Frontend lưu `login_ticket` (ví dụ trong `sessionStorage`) rồi chuyển trình duyệt sang `authorization_url`.

Bước 2: sàn redirect về `redirect_uri?code=...&state=...`, frontend gửi lại cho backend:
```bash
curl -X POST http://localhost:8080/api/v1/auth/sso/callback \
  -H "Content-Type: application/json" \
  -d '{"tenant_code": "exness", "code": "<code>", "state": "<state>", "login_ticket": "<login_ticket>"}'
```
> Phản hồi trả về `access_token`, `refresh_token`, `user_id`, `tenant_id`, `tenant_user_id`.

Cấu hình một sàn: client secret lưu dạng mã hóa AES-256-GCM bằng `DATA_ENCRYPTION_KEY`:
```bash
cd services/auth-svc
DATA_ENCRYPTION_KEY=<base64 32 byte> go run ./cmd/encrypt-sso-secret   # nhập secret qua stdin
# UPDATE tenants SET sso_issuer='https://sso.exness.com', sso_client_id='zentrix-prod',
#   sso_client_secret_enc='<kết quả v1:...>' WHERE code='exness';
```

#### Chạy với sàn giả lập (chưa kết nối sàn thật)
`tools/broker-sim` đóng vai sàn ở cả 3 chỗ trong [hợp đồng dữ liệu](docs/business/broker-data-contract.md): **SSO** (OIDC + PKCE), **webhook** đã ký, và **API sao kê** cho broker-svc kéo về. Sàn giả và broker-svc dùng chung định nghĩa `pkg/core/contracts/brokerv1`, nên không thể lệch định dạng nhau.

```bash
make run-infra && make jwt-keys && make migrate
make sim-setup        # tạo .sim.env + .sim-seed.sql, seed tenant "sim" và admin@sim.local
```

Mỗi terminal: `set -a && . ./.sim.env && set +a`, export key JWT, rồi chạy `make run-auth`, `make run-wallet`, `make run-broker` và `make run-broker-sim` (cổng 9100).

```bash
SIM=http://localhost:9100
curl -XPOST $SIM/sim/seed                          # Minh (partner), Lan, Hùng, mỗi người 1 tài khoản USD -> webhook
make sim-login CLIENT=sim-minh                     # đăng nhập SSO end-to-end, in access_token / tenant_user_id
curl $SIM/sim/state                                # xem khách, tài khoản, lệnh
curl -XPOST $SIM/sim/trades -d '{"account_number":"51200003","count":3}'                     # lệnh -> webhook
curl -XPOST $SIM/sim/trades -d '{"account_number":"51200003","count":1,"drop_webhook":true}' # mô phỏng webhook bị rớt
curl -XPOST $SIM/sim/clawbacks -d '{"ticket":"88800001","amount":"2"}'                        # clawback vào sao kê hôm nay
# Admin kéo sao kê hôm nay (lệnh bị rớt được bù, clawback được áp dụng):
curl -XPOST "localhost:8082/api/v1/brokers/sim/statements/pull?date=$(date -u +%F)" -H "Authorization: Bearer <ADMIN_TOKEN>"
```

- Trang đăng nhập của sàn giả: `http://localhost:9100/authorize?...` (frontend được redirect tới). Thêm `login_hint=<client_id>` để bỏ qua bước chọn khách.
- Tài khoản USC (cent) được trả 800 USC/lot (tức 8 USD). Mặc định 8 USD/lot, đổi bằng `rebate_per_lot`.
- Sàn giả lưu trạng thái ở `.sim-state.json`, sao kê các ngày cũ vẫn còn sau khi khởi động lại. API `/sim/*` không có xác thực, nên chỉ lắng nghe trên `127.0.0.1`.

#### Dữ liệu từ sàn (broker-svc)
Định dạng đầy đủ: [`docs/business/broker-data-contract.md`](docs/business/broker-data-contract.md). Có 2 hướng nhận: sàn đẩy (webhook, hoặc Admin upload sao kê) và Zentrix kéo sao kê hằng ngày (`BROKER_STATEMENT_SOURCES`). broker-svc gửi sang wallet-svc qua topic Kafka `broker.rebate-events`, định dạng ở `pkg/core/contracts`.

#### Webhook từ sàn
Mỗi sàn có một secret HMAC riêng và bị gắn cứng với một tenant. Webhook chỉ được ghi trade vào **tenant của chính sàn đó**:
```bash
# code:tenant-uuid:secret (secret >= 32 ký tự, không chứa dấu phẩy; nhiều sàn ngăn cách bằng dấu phẩy)
export BROKER_WEBHOOK_SECRETS="exness:<TENANT_UUID>:$(openssl rand -hex 32)"
```
Sàn ký mỗi request như sau (lệch giờ quá 5 phút bị từ chối):
```text
X-Zentrix-Timestamp: <unix seconds>
X-Zentrix-Signature: sha256=<hex(HMAC-SHA256(secret, timestamp + "." + raw body))>
```

#### c. Lấy thông tin cá nhân (Profile)
Sử dụng `access_token` nhận được ở trên:
```bash
curl -X GET http://localhost:8080/api/v1/auth/me \
  -H "Authorization: Bearer <ACCESS_TOKEN>"
```

#### d. Đăng nhập Quản trị viên (Admin Login)
```bash
curl -X POST http://localhost:8080/api/v1/auth/admin/login \
  -H "Content-Type: application/json" \
  -d '{
    "email": "ops@zentrix.io",
    "password": "AdminPassword123!",
    "totp_code": "123456"
  }'
```

---

### 5.2. Wallet Service (`wallet-svc`)

> 📖 **Swagger UI Trực Quan**: Mở trình duyệt tại [http://localhost:8081/swagger/](http://localhost:8081/swagger/) để tra cứu đầy đủ 17 endpoints Affiliate, Sổ cái, Giao kèo và Rút tiền.

#### a. Kiểm tra Health & Metrics
```bash
curl http://localhost:8081/health
curl http://localhost:8081/metrics
```

#### b. Quản lý Cây Đại Lý 3 Tầng (Tree Management)
- **Khởi tạo F0 (Tổng đại lý do Admin tạo)**:
  ```bash
  curl -X POST http://localhost:8081/api/v1/wallet/tree/f0 \
    -H "Content-Type: application/json" \
    -d '{
      "tenant_id": "<TENANT_UUID>",
      "user_id": 1001,
      "external_uuid": "f0-minh",
      "referral_code": "MINH888"
    }'
  ```

- **Trader / IB nhập mã giới thiệu để vào cây**:
  ```bash
  curl -X POST http://localhost:8081/api/v1/wallet/tree/link \
    -H "Content-Type: application/json" \
    -d '{
      "tenant_id": "<TENANT_UUID>",
      "tenant_user_id": "<TENANT_USER_UUID>",
      "referral_code": "MINH888"
    }'
  ```

- **Tra cứu tuyến dưới (Downline - giấu tuyến trên, minh bạch tuyến dưới)**:
  ```bash
  curl -X GET http://localhost:8081/api/v1/wallet/tree/<TENANT_UUID>/<TENANT_USER_UUID>
  ```

#### c. Thiết Lập Giao Kèo Hoa Hồng (Agreements R1 / R2)
- **F0 đặt % cho F1 (Giao kèo R1)**:
  ```bash
  curl -X POST http://localhost:8081/api/v1/wallet/agreements/r1 \
    -H "Content-Type: application/json" \
    -d '{
      "tenant_id": "<TENANT_UUID>",
      "f0_tenant_user_id": "<F0_UUID>",
      "f1_tenant_user_id": "<F1_UUID>",
      "rate": "70.00"
    }'
  ```

- **F1 đặt % chung cho toàn bộ F2 (Giao kèo R2)**:
  ```bash
  curl -X POST http://localhost:8081/api/v1/wallet/agreements/r2 \
    -H "Content-Type: application/json" \
    -d '{
      "tenant_id": "<TENANT_UUID>",
      "f1_tenant_user_id": "<F1_UUID>",
      "rate": "40.00"
    }'
  ```

#### d. Tra Cứu Số Dư Ví (3 Loại Số Dư)
Tra cứu số dư **Khả dụng (Available)**, **Đang xử lý (Pending)**, và **Đã rút (Total Withdrawn)**:
```bash
curl -X GET "http://localhost:8081/api/v1/wallet/balances/<TENANT_UUID>/<TENANT_USER_UUID>"
```

#### e. Đăng Ký Ví BEP-20 & Xác Thực OTP 15 Phút
- **Bước 1: Đăng ký địa chỉ ví EVM (`0x...`)**:
  ```bash
  curl -X POST http://localhost:8081/api/v1/wallet/payout-wallets \
    -H "Content-Type: application/json" \
    -d '{
      "tenant_id": "<TENANT_UUID>",
      "tenant_user_id": "<TENANT_USER_UUID>",
      "wallet_address": "0x71C826A8FB72A3163cd028615A807a909D3E90bE"
    }'
  ```
  *(Ví tạo mới ở trạng thái `PENDING_OTP`, mã xác thực OTP có hiệu lực 15 phút được gửi tới email của user)*.

- **Bước 2: Xác thực OTP để kích hoạt ví sang trạng thái `ACTIVE`**:
  ```bash
  curl -X POST http://localhost:8081/api/v1/wallet/payout-wallets/verify-otp \
    -H "Content-Type: application/json" \
    -d '{
      "payout_wallet_id": "<PAYOUT_WALLET_UUID>",
      "otp_code": "123456"
    }'
  ```

#### f. Tạo Lệnh Rút Tiền USDT (BEP-20)
Quy đổi **1 USD = 1 USDT**, rút tối thiểu **10 USDT**, phí cố định **0.2 USDT**, xác nhận sau **15 block**:
```bash
curl -X POST http://localhost:8081/api/v1/wallet/withdrawals/request \
  -H "Content-Type: application/json" \
  -d '{
    "tenant_id": "<TENANT_UUID>",
    "tenant_user_id": "<TENANT_USER_UUID>",
    "user_wallet_id": "<USER_WALLET_UUID>",
    "amount": "100.000000",
    "wallet_address": "0x71C826A8FB72A3163cd028615A807a909D3E90bE",
    "idempotency_key": "req-wd-001"
  }'
```

---

## 📚 Tài Liệu Đặc Tả & Cơ Sở Dữ Liệu (Deep Links)

### Giao Diện API Documentation (Swagger / OpenAPI UI)
| Dịch vụ | Đường dẫn Swagger UI Trực quan | File Đặc tả OpenAPI (Import Postman) |
| :--- | :--- | :--- |
| **Auth Service** | [http://localhost:8080/swagger/](http://localhost:8080/swagger/) | [`services/auth-svc/docs/swagger.json`](services/auth-svc/docs/swagger.json) |
| **Wallet Service** | [http://localhost:8081/swagger/](http://localhost:8081/swagger/) | [`services/wallet-svc/docs/swagger.json`](services/wallet-svc/docs/swagger.json) |
| **Broker Service** | [http://localhost:8082/swagger/](http://localhost:8082/swagger/) | [`services/broker-svc/docs/swagger.json`](services/broker-svc/docs/swagger.json) |
| **Payout Service** | [http://localhost:8083/swagger/](http://localhost:8083/swagger/) | [`services/payout-svc/docs/swagger.json`](services/payout-svc/docs/swagger.json) |
| **Notification Service** | [http://localhost:8084/swagger/](http://localhost:8084/swagger/) | [`services/notification-svc/docs/swagger.json`](services/notification-svc/docs/swagger.json) |

### Đặc Tả Nghiệp Vụ & Thiết Kế CSDL
Mọi quy tắc nghiệp vụ và lược đồ dữ liệu đều tuân thủ chặt chẽ theo hai tài liệu nguồn:

| Tài liệu | Đường dẫn | Nội dung tóm lược |
| :--- | :--- | :--- |
| **Đặc tả nghiệp vụ Affiliate** | [`docs/business/user-spec.md`](docs/business/user-spec.md) | - Cây đại lý 3 tầng: `F0 → F1 → F2`, giấu tuyến trên, minh bạch tuyến dưới.<br/>- 2 giao kèo hoa hồng: F0 chia cho F1 ($R1$), F1 chia tiếp cho F2 ($R2$).<br/>- Chốt hoa hồng tính theo **giờ đóng lệnh** (không phụ thuộc giờ mở lệnh hay giờ tiền về).<br/>- Phân bổ làm tròn xuống sàn 6 chữ số thập phân (`NUMERIC(20,6)`), phần dư bù về người chia.<br/>- Thu hồi hoa hồng (Clawback): trừ thẳng vào số dư Khả dụng theo % ban đầu (có thể âm).<br/>- Rút tiền USDT qua mạng BNB Chain (BEP-20), phí 0.2 USDT, xác nhận đủ 15 block chain. |
| **Giải thích Lược đồ CSDL** | [`docs/database/schema.md`](docs/database/schema.md) | - Định nghĩa chi tiết 14 bảng: `tenants`, `users`, `admins`, `tenant_users`, `trading_accounts`, `commission_agreements`, `rebate_history`, `wallet_accounts`, `ledger_entries`, `user_wallets`, `withdrawals`, `outbox_messages`...<br/>- Ràng buộc khóa ngoại, chỉ mục hiệu năng cao và mẫu dữ liệu tham chiếu chuẩn. |
| **Sơ đồ ERD Cơ sở dữ liệu** | [`docs/database/erd.drawio`](docs/database/erd.drawio) | Biểu đồ thực thể quan hệ trực quan mô tả liên kết bảng trong hệ thống. |

---

## 🛠️ Lệnh Phát Triển Thường Dùng (Makefile Cheat Sheet)

| Lệnh | Ý nghĩa & Mô tả chức năng |
| :--- | :--- |
| `make run-infra` | Khởi chạy Docker containers (PostgreSQL, Redis, Kafka KRaft) chạy ngầm (`-d`). |
| `make stop-infra` | Dừng và hạ toàn bộ containers hạ tầng local. |
| `make run-auth` | Khởi chạy trực tiếp `services/auth-svc` trên cổng `8080`. |
| `make run-wallet` | Khởi chạy trực tiếp `services/wallet-svc` trên cổng `8081`. |
| `make swagger` | Tự động quét annotations và biên dịch lại Swagger UI (OpenAPI) cho cả 5 microservices. |
| `make test` | Chạy bộ kiểm thử tự động với cờ kiểm tra Race condition (`go test -race`) trên toàn bộ workspace modules. |
| `make build` | Biên dịch toàn bộ các microservices ra file nhị phân tại thư mục `bin/`. |
| `make lint` | Chạy `go vet` kiểm tra lỗi cú pháp và type safety trên toàn bộ Go workspace. |
| `make tidy` | Tự động đồng bộ và dọn dẹp các tệp `go.mod`, `go.sum` của cả 9 modules độc lập. |
| `make clean` | Dọn dẹp thư mục chứa file biên dịch (`bin/`). |

---

## ❓ Xử Lý Sự Cố Thường Gặp (Troubleshooting)

<details>
<summary><b>1. Lỗi xung đột cổng 5433 hoặc 6379 khi chạy <code>make run-infra</code>?</b></summary>
Máy bạn có thể đang chạy dịch vụ PostgreSQL hoặc Redis local khác. Kiểm tra bằng lệnh:
<code>sudo lsof -i :5433</code> hoặc <code>sudo lsof -i :6379</code>. Bạn có thể tắt dịch vụ đang xung đột hoặc đổi cổng ánh xạ phía Host trong file <code>docker-compose.yml</code>.
</details>

<details>
<summary><b>2. Tại sao User không thể đăng nhập bằng email và mật khẩu tại <code>/api/v1/auth/login</code>?</b></summary>
Theo thiết kế chuẩn tại <code>docs/business/user-spec.md</code> (Mục 2) và <code>docs/database/schema.md</code>, bảng <code>users</code> không lưu mật khẩu. Mọi Trader và IB đều xác thực qua cơ chế Broker SSO (OIDC) tại <code>/api/v1/auth/sso/authorize</code> và <code>/api/v1/auth/sso/callback</code>. Endpoint <code>/api/v1/auth/admin/login</code> chỉ dành riêng cho Quản trị viên nội bộ (Admin).
</details>

<details>
<summary><b>3. Làm sao cấu hình kết nối DB và JWT cho <code>wallet-svc</code>?</b></summary>
Khác với <code>auth-svc</code> dùng file cấu hình YAML, <code>wallet-svc</code> nhận cấu hình chuẩn 12-Factor App qua các biến môi trường:
<code>PORT</code> (mặc định 8081), <code>DB_HOST</code> (localhost), <code>DB_PORT</code> (5433), <code>DB_USER</code> (admin), <code>DB_PASSWORD</code> (admin123), <code>DB_NAME</code> (auth-service), <code>AUTH_JWT_PUBLIC_KEY_FILE</code> hoặc <code>AUTH_JWT_PUBLIC_KEY</code> (bắt buộc; public key RS256 của auth-svc, tạo bằng <code>make jwt-keys</code>).
</details>

<details>
<summary><b>4. Khi số dư Khả dụng bị âm do sàn thu hồi hoa hồng (Clawback) thì xử lý thế nào?</b></summary>
Khi số dư Khả dụng âm, hệ thống sẽ tự động chặn mọi yêu cầu rút tiền mới. Khi có hoa hồng giao dịch phát sinh tiếp theo, tiền sẽ tự động được bù trừ vào phần dư âm cho đến khi số dư khả dụng lớn hơn hoặc bằng 0.
</details>

<details>
<summary><b>5. Lỗi <code>Request Header Fields Too Large</code> (HTTP 431) khi mở trên trình duyệt?</b></summary>
<b>Nguyên nhân</b>: Trình duyệt gửi kèm toàn bộ cookies cũ đã lưu trên domain <code>localhost</code> (từ các dự án khác), làm tổng dung lượng headers vượt quá giới hạn đệm ban đầu.<br/>
<b>Cách xử lý</b>:
1. Mở cửa sổ ẩn danh (Incognito) hoặc mở DevTools (<code>F12</code>) &gt; chọn <b>Application</b> &gt; <b>Cookies</b> &gt; chuột phải vào <code>http://localhost</code> và chọn <b>Clear</b>.
2. Hệ thống hiện tại đã nâng cấu hình <code>ReadBufferSize</code> lên <b>16KB (16384 bytes)</b> theo chuẩn Microservices, có thể tùy chỉnh thêm qua biến môi trường <code>READ_BUFFER_SIZE</code>.
</details>
