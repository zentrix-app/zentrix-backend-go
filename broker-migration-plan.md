# Kế Hoạch Bóc Tách & Migrate Toàn Diện Broker Sang Repository Độc Lập

> **Mục tiêu:** Tách toàn bộ module Broker (`broker-svc`, `broker-sim`, `brokerv1 contract`) ra một repository GitHub độc lập hoàn toàn (`zentrix-broker-svc`). Đồng thời, dọn sạch triệt để toàn bộ "tàn dư" của broker bên trong Monorepo `zentrix-backend-go`.

---

## 🏗️ 1. Kiến Trúc & Ranh Giới Sau Khi Tách (Target Architecture)

```
┌─────────────────────────────────────────────────────────┐
│ REPO MỚI: zentrix-broker-svc (Standalone Microservice)  │
│                                                         │
│  ├── cmd/broker-svc/ (Standalone HTTP/Webhook Server)    │
│  ├── cmd/broker-sim/ (Standalone Simulator & CLI Tool)  │
│  ├── internal/                                          │
│  │    ├── config, entity, http, parser, repository, svc  │
│  ├── pkg/brokerv1/   (Contract & HMAC signature v1)     │
│  ├── migrations/     (Own PostgreSQL schema / tables)   │
│  └── Dockerfile, docker-compose.yml, Makefile           │
└───────────────────────────┬─────────────────────────────┘
                            │
               Giao tiếp decoupled:
               • Option 1: Redis Streams / PubSub (Sẵn có trong Docker Compose)
               • Option 2: Internal HTTP Webhook / REST Endpoint tới Core
                            │
┌───────────────────────────▼─────────────────────────────┐
│ REPO HIỆN TẠI: zentrix-backend-go (Cleaned Monolith)    │
│                                                         │
│  ├── cmd/server/       (Chỉ còn Auth, Wallet, Payout,   │
│  │                      Notification - Gỡ bỏ BrokerMod) │
│  ├── services/wallet/  (Nhận Rebate Events qua Consumer)│
│  └── go.work           (Gỡ bỏ ./services/broker-svc     │
│                         và ./tools/broker-sim)          │
└─────────────────────────────────────────────────────────┘
```

---

## 📋 2. Chi Tiết Các Giai Đoạn Thực Hiện (Phased Execution)

### Phase 1: Chuẩn Bị & Khởi Tạo Repo Mới Trên GitHub
- [ ] **1.1. Tạo repo GitHub mới:**
  - Tên repo: `zentrix-broker-svc` (hoặc theo namespace của bạn: `github.com/zentrix-app/zentrix-broker-svc`).
  - Khởi tạo với License, `.gitignore` cho Go, README.
- [ ] **1.2. Thiết lập cấu trúc thư mục độc lập (Clean Layout):**
  ```
  zentrix-broker-svc/
  ├── cmd/
  │   ├── broker-svc/       # main.go cho broker HTTP server
  │   └── broker-sim/       # main.go cho simulator & CLI tool
  ├── configs/              # config.yaml cho service
  ├── docs/                 # Swagger API spec & Broker integration contract
  ├── internal/             # Toàn bộ business logic chuyển từ services/broker-svc
  │   ├── config/
  │   ├── entity/
  │   ├── http/
  │   ├── parser/
  │   ├── repository/
  │   └── service/
  ├── pkg/
  │   └── brokerv1/         # Di chuyển từ pkg/core/contracts/brokerv1
  ├── migrations/           # Schema riêng cho broker (inbound_records, tenant_statements, trading_accounts)
  ├── Dockerfile
  ├── docker-compose.yml
  ├── go.mod
  └── Makefile
  ```
- [ ] **1.3. Độc lập hóa Dependencies (Self-Contained):**
  - Chuyển các contracts từ `pkg/core/contracts/brokerv1` sang `pkg/brokerv1`.
  - Thay thế dependencies từ `pkg/core` (logger, response helpers, database connection) bằng standard library hoặc internal package gọn nhẹ trong repo mới để không còn phụ thuộc ngược lại vào `zentrix-backend-go`.
  - Khởi tạo `go.mod` chuẩn: `module github.com/zentrix-app/zentrix-broker-svc`.
- [ ] **1.4. Build & Chạy Test trên Repo mới:**
  - `go test ./...` đạt 100% pass cho parser, HMAC signature, handler, và simulator.
  - Chạy thử nghiệm local standalone.

---

### Phase 2: Thiết Kế Điểm Giao Tiếp (Integration Point) Giữa 2 Repo
- [ ] **2.1. Xác định phương thức truyền `TopicRebateEvents`:**
  - **Lựa chọn 1 (Khuyến nghị): Redis Streams**
    - Broker Service push trade/clawback event vào Redis Stream (`stream:broker:rebate-events`).
    - `wallet-svc` trong `zentrix-backend-go` chạy Consumer Worker đọc từ Redis Stream này để xử lý chia hoa hồng/trả rebate.
  - **Lựa chọn 2: Internal HTTP Webhook**
    - `zentrix-backend-go` mở 1 internal endpoint `/internal/v1/rebates/events` có HMAC/API key.
    - Broker Service đẩy HTTP POST khi có trade mới.
- [ ] **2.2. Triển khai Subscriber/Consumer bên `zentrix-backend-go`:**
  - Giữ lại contract sự kiện `contracts.TradeClosed` & `contracts.TopicRebateEvents` trong `wallet-svc`.
  - Chuyển `TradeIngestionWorker` từ in-memory bus sang đọc từ event adapter mới.

---

### Phase 3: Dọn Dẹp Triệt Để "Tàn Dư" Trên `zentrix-backend-go` (Cleanup)
- [ ] **3.1. Gỡ bỏ khỏi `go.work`:**
  - Xóa dòng `./services/broker-svc`.
  - Xóa dòng `./tools/broker-sim`.
- [ ] **3.2. Xóa các thư mục nguồn:**
  - `rm -rf services/broker-svc`
  - `rm -rf tools/broker-sim`
  - `rm -rf bin/broker-svc bin/broker-sim`
- [ ] **3.3. Dọn `cmd/server` (Monoservice):**
  - Gỡ bỏ import `brokerModule "github.com/zentrix-app/zentrix-backend-go/services/broker-svc/module"`.
  - Xóa `brokerMod` khởi tạo trong `cmd/server/main.go`.
  - Xóa cấu hình routes `/swagger/broker/*` và tenant seed cho simulator trong `cmd/server/main.go`.
  - Xóa `replace github.com/zentrix-app/zentrix-backend-go/services/broker-svc` khỏi `cmd/server/go.mod`.
  - Dọn các e2e test liên quan đến webhook broker trực tiếp trong `cmd/server/e2e_integration_test.go`.
- [ ] **3.4. Dọn `Makefile`:**
  - Bỏ `broker-svc` khỏi biến `SERVICES`.
  - Bỏ `tools/broker-sim` khỏi biến `TEST_MODULES`.
  - Xóa các task: `run-broker-sim`, `sim-login`, build `bin/broker-sim`, seed simulator.
  - Cập nhật task `swag` (bỏ generate docs cho `broker-svc`).
- [ ] **3.5. Dọn Nginx Ingress & Environment:**
  - Điều chỉnh proxy route `/api/v1/brokers/*` trong Nginx Ingress trỏ sang container/host của `zentrix-broker-svc` mới (thay vì trỏ vào `zentrix-server:8080`).
  - Gỡ bỏ các biến môi trường không dùng trong `.env` (`BROKER_CODE`, `BROKER_NAME`, `.sim.env`).

---

### Phase 4: Kiểm Thử & Nghiệm Thu (Verification)
- [ ] **4.1. Monorepo Build Check:**
  - `go work sync`
  - `go build ./cmd/server` thành công, không còn bất kỳ import chéo nào tới `broker-svc`.
  - Chạy `make test` toàn bộ monorepo pass 100%.
- [ ] **4.2. Repo Mới Build & Test Check:**
  - Repo `zentrix-broker-svc` build cả 2 binary (`broker-svc` và `broker-sim`) độc lập.
  - Chạy integration test xác thực luồng HMAC webhook và CSV statement pull.
- [ ] **4.3. End-to-End Test Liên Repo:**
  - Chạy `broker-sim` đẩy webhook vào `zentrix-broker-svc`.
  - `zentrix-broker-svc` xử lý và publish sự kiện sang `zentrix-backend-go`.
  - `wallet-svc` nhận sự kiện, ghi sổ rebate và cập nhật số dư thành công.

---

## 🔒 3. Nguyên Tắc An Toàn (Safety Rules)
1. **Quyền Commit của User:** Toàn bộ lệnh Git (tạo repo, push remote, commit xóa tàn dư) sẽ cung cấp dưới dạng hướng dẫn lệnh terminal rõ ràng, AI không tự tiện commit hoặc push remote.
2. **Backup Branch:** Trước khi xóa bất kỳ file nào trong `zentrix-backend-go`, tạo một branch backup (ví dụ: `backup/pre-broker-split`).
