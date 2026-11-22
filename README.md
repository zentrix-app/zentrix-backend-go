## 🏛️ 1. Kiến trúc hệ thống (System Architecture)

### 1.1. Sơ đồ kiến trúc tổng thể (Architecture Diagram)

```mermaid
flowchart TB
    subgraph Clients["🌐 Tầng truy cập & Đối tác bên ngoài"]
        WebUser["Frontend / End-Users"]
        AdminUser["Quản trị viên (Admin 2FA)"]
        Brokers["Sàn giao dịch đối tác (Exness, XM)"]
        Blockchain["Mạng lưới Blockchain (BEP-20)"]
    end

    subgraph Gateway["🚪 Ingress Gateway (Nginx)"]
        Ingress["Nginx Ingress (:8000)\n- Leaky Bucket Rate Limiting\n- Reverse Proxy / Routing\n- X-Request-ID Correlation\n- Real-IP Resolution & Cloudflare Tunnel"]
    end

    subgraph Monolith["⚙️ Zentrix Monoservice (:8080) (Modular Monolith)"]
        Server["cmd/server (bin/zentrix-server)\nQuản lý vòng đời qua pkg/core/app"]
        subgraph Modules["Các Module nghiệp vụ (Echo v4)"]
            AuthMod["auth\n- OIDC Broker SSO\n- Admin 2FA TOTP\n- RS256 JWT Minting\n- Multi-tenant"]
            WalletMod["wallet\n- Cây hoa hồng F0/F1/F2\n- Số dư NUMERIC(20,6)\n- Transactional Outbox\n- Khóa bi quan"]
            BrokerMod["broker\n- HMAC-SHA256 Webhook Ingestion\n- Statement Pull & Reconcile\n- Data Contracts"]
            PayoutMod["payout\n- Quản lý lệnh rút tiền crypto\n- Ký giao dịch USDT BEP-20\n- Poller 15 Blocks Confirmation"]
            NotifyMod["notification\n- Gửi email OTP / Cảnh báo\n- Event Consumer"]
        end
        EventBus{{"In-Memory EventBus (Zero Kafka)\npkg/core/messaging.MemoryBus"}}
    end

    subgraph StorageMonitoring["💾 Tầng Lưu trữ & Giám sát"]
        Postgres[("PostgreSQL 16 (:5433)\nNative SQL + pgxpool\n17 bảng dữ liệu tập trung")]
        Redis[("Redis 7 (:6379)\nSession & Token Blacklist")]
        Prometheus["Prometheus v2.51.0 (:9090)\nAlertmanager v0.27.0 (:9093)"]
    end

    WebUser -->|HTTPS| Ingress
    AdminUser -->|HTTPS| Ingress
    Brokers -->|Webhook HMAC| Ingress

    Ingress -->|Reverse Proxy :8080| Server
    Server --> Modules

    Modules -->|Connection Pool| Postgres
    AuthMod & WalletMod -->|State / Cache| Redis

    WalletMod -->|Atomic Outbox Write| Postgres
    WalletMod -.->|Dispatch Outbox Event| EventBus
    BrokerMod -.->|Publish Rebate Event| EventBus
    PayoutMod -.->|Publish Payout Status| EventBus

    EventBus -.->|In-Process Rebate Consumer| WalletMod
    EventBus -.->|In-Process Withdrawal Consumer| PayoutMod
    EventBus -.->|In-Process Notification Consumer| NotifyMod

    PayoutMod <-->|Broadcast & Confirm| Blockchain

    Prometheus -.->|Scrape :8080/metrics| Server
```

### 1.2. Phân chia cấu trúc Monorepo (Flat Idiomatic Go)
Dự án được cấu trúc theo mô hình **Go Workspaces (`go.work`)** gồm 10 modules vật lý:
- `cmd/server`: Binary Monoservice thống nhất (`bin/zentrix-server`) vận hành toàn bộ 5 modules nghiệp vụ trên cổng `:8080`.
- `pkg/core`: Thư viện lõi dùng chung (Telemetry Metrics & Real Latency Histograms, RS256 JWT Security, Transactional Outbox Worker, In-memory EventBus `messaging.MemoryBus`).
- `services/auth-svc`: Module xác thực, OIDC Broker SSO, Admin 2FA TOTP và cấp phát token RS256.
- `services/wallet-svc`: Module kế toán ví, cây hoa hồng 3 tầng, tính toán rebate và Transactional Outbox.
- `services/broker-svc`: Module tiếp nhận dữ liệu giao dịch từ sàn (Webhook HMAC-SHA256 và Daily Statement Pull).
- `services/payout-svc`: Module xử lý rút tiền on-chain BEP-20 và background worker giám sát 15 block confirmation.
- `services/notification-svc`: Module gửi email thông báo OTP qua in-process event.
- `cmd/migrate`: Công cụ CLI thực thi database migration độc lập.
- `migrations`: Bộ mã nguồn SQL migration đơn nhất (Single Consolidated Baseline).
- `tools/broker-sim`: Giả lập sàn giao dịch đối tác phục vụ local development và integration test.

*(Ghi chú: Mỗi service trong `services/` vẫn giữ entrypoint `cmd/main.go` độc lập phục vụ nhu cầu debug hoặc cô lập lỗi module trong môi trường dev).*

---

## ⚡ 2. Cơ chế hoạt động cốt lõi (Operational Mechanisms)

### 2.1. Cơ chế Transactional Outbox Pattern & In-Process Event Dispatching
Để loại bỏ triệt để rủi ro **Dual-write Problem** (dữ liệu ghi vào database thành công nhưng lỗi truyền phát làm mất sự kiện, gây sai lệch số dư), hệ thống triển khai chặt chẽ mô hình **Transactional Outbox** kết hợp cùng In-Memory EventBus (`messaging.MemoryBus`):

```mermaid
sequenceDiagram
    autonumber
    actor Client as Người dùng / API Caller
    participant Handler as Wallet HTTP Handler
    participant Service as Wallet Service
    participant DB as PostgreSQL (pgxpool)
    participant Worker as Outbox Worker (Goroutine)
    participant Bus as In-Memory EventBus
    participant Consumer as Payout / Event Subscriber

    Client->>Handler: POST /api/v1/wallet/withdrawals
    Handler->>Service: RequestWithdrawal(ctx, req)
    Note over Service,DB: Mở Database Transaction (txCtx)
    Service->>DB: Khóa bi quan & trừ số dư ví (SELECT ... FOR UPDATE)
    Service->>DB: Tạo bản ghi yêu cầu rút tiền (INSERT INTO withdrawals)
    Service->>DB: Ghi bản ghi sự kiện (INSERT INTO outbox_messages: status='pending')
    Note over Service,DB: Commit Transaction đồng thời (Atomicity)
    Service-->>Handler: Phản hồi tạo lệnh thành công (201 Created)
    Handler-->>Client: Trả về Withdrawal ID

    loop Định kỳ mỗi Polling Interval
        Worker->>DB: SELECT * FROM outbox_messages WHERE status='pending' FOR UPDATE SKIP LOCKED LIMIT 50
        Worker->>Bus: Dispatch sự kiện vào topic 'withdrawals-requested'
        alt Dispatch EventBus thành công
            Worker->>DB: UPDATE outbox_messages SET status='published', published_at=NOW()
        else Dispatch EventBus thất bại
            Worker->>DB: Tăng retry_count, tính toán exponential backoff
        end
    end

    Bus->>Consumer: In-process chuyển giao sự kiện với Idempotency Key
```

- **Nguyên lý bảo đảm**:
  1. Trừ số dư và ghi nhận `outbox_messages` xảy ra trong cùng một transaction `txCtx`.
  2. `OutboxWorker` độc lập sử dụng câu lệnh `SELECT ... FOR UPDATE SKIP LOCKED` để đọc và dispatch trực tiếp vào `messaging.MemoryBus` in-process với độ trễ micro-giây, zero network overhead.
  3. Consumer xử lý với cơ chế **Idempotency Guard**: kiểm tra trạng thái trước khi thực thi để bảo đảm tính đúng đắn theo chuẩn *At-least-once Delivery*.

### 2.2. Xác thực và Bảo vệ Gateway (Security & Auth Model)
- **Cơ chế Khóa bất đối xứng RS256**:
  - `auth-svc` nắm giữ Private Key để ký (mint) Access Token và Refresh Token.
  - Các dịch vụ tài nguyên (`pkg/core/middleware`) chỉ giữ Public Key (`AUTH_JWT_PUBLIC_KEY`). Việc giải mã và kiểm tra chữ ký diễn ra hoàn toàn stateless mà không cần gọi ngược về `auth-svc`.
- **Cơ chế Phân loại người dùng**:
  - **End-User (Khách hàng)**: Đăng nhập qua OIDC Tenant Broker SSO. Không lưu mật khẩu người dùng cuối trong hệ thống.
  - **Admin (Quản trị viên)**: Đăng nhập bằng Email + Bcrypt password + 2FA TOTP (Google Authenticator).
- **Bảo vệ Gateway qua Nginx Ingress**:
  - Rate limiting theo thuật toán Leaky Bucket phân cấp theo IP và Client type.
  - Route `/api/v1/auth/admin/login`: Giới hạn nghiêm ngặt chống brute-force mật khẩu và OTP.
  - Route `/api/v1/brokers/webhooks`: Bỏ qua xác thực JWT, yêu cầu header chữ ký `X-Zentrix-Signature` (HMAC-SHA256 với Secret Key của từng sàn), giới hạn payload 10MB.
  - Route `/api/v1/wallet/withdrawals`: Yêu cầu JWT token hợp lệ + Rate-limiting chống spam lệnh rút.

### 2.3. Độ chính xác tài chính & Tính toán hoa hồng (Financial Math Precision)
- **Kiểu dữ liệu**: Cột số dư và giao dịch sử dụng `NUMERIC(20,6)` trên PostgreSQL.
- **Quy tắc làm tròn**: Tuyệt đối không dùng số thực `float64` cộng dồn để tránh lỗi sai số dấu phẩy động (floating-point drift). Toàn bộ phép tính chia tỷ lệ hoa hồng làm tròn sàn xuống 6 chữ số thập phân:
  $$\text{Rebate} = \frac{\lfloor x \times 10^6 \rfloor}{10^6}$$
- **Bảo toàn phần dư**: Phần dư thập phân sau phép chia cây hoa hồng 3 cấp ($F_0 \rightarrow F_1 \rightarrow F_2$) luôn được dồn về cho bên chia cấp trên ($F_0$ hoặc $F_1$) để bảo đảm tổng chi trả đúng bằng tổng tiền sàn trích xuất: $\sum Rebate = P$.
- **Cơ chế Clawback (Truy thu hoa hồng)**: Khi sàn hủy giao dịch hoặc phát hiện gian lận, sàn gửi yêu cầu clawback. Hệ thống cho phép số dư ví âm tạm thời để ghi nhận nợ nếu số dư khả dụng không đủ, đồng thời khóa yêu cầu rút tiền cho đến khi số dư dương trở lại.

### 2.4. Vòng đời rút tiền Blockchain (Payout Lifecycle)
1. User gửi yêu cầu rút USDT BEP-20 (tỷ giá 1 USD = 1 USDT, phí rút cố định 0.2 USDT).
2. `wallet` trừ số dư khả dụng, ghi nhận Outbox message vào bảng `outbox_messages` trong cùng database transaction.
3. Outbox worker dispatch sự kiện `withdrawals-requested` vào In-Memory EventBus (`messaging.MemoryBus`).
4. `payout` subscriber nhận sự kiện in-process, xác thực địa chỉ ví EVM hợp lệ và kiểm tra Idempotency.
5. Hot Wallet ký và phát sóng giao dịch lên mạng blockchain BNB Smart Chain.
6. Background Poller liên tục kiểm tra trạng thái giao dịch cho đến khi đủ **15 block confirmations**.
7. Khi xác nhận thành công, `payout` phát sự kiện `withdrawals-status-updated` qua EventBus để `wallet` chuyển trạng thái sang `COMPLETED`.

---

## 💡 3. Các quyết định kỹ thuật cốt lõi (ADRs)

| ADR | Lựa chọn kỹ thuật | Phương án thay thế đã bỏ | Lý do & Đánh đổi kiến trúc |
|---|---|---|---|
| **ADR 01** | **Native SQL + `pgx/v5` (`pgxpool.Pool`)** | GORM ORM | GORM sinh query ẩn, reflection chậm, khó kiểm soát connection leak và không tối ưu cho `FOR UPDATE SKIP LOCKED`. `pgx/v5` cho hiệu năng truy vấn tối đa, tường minh và hỗ trợ transaction context (`database.DBTX`) an toàn. |
| **ADR 02** | **Echo v4 Framework** | GoFiber v2 | GoFiber dựa trên `valyala/fasthttp` không tuân thủ chuẩn `net/http` của Go, gây xung đột thư viện đo lường và khó viết integration test. Echo v4 chuẩn `net/http`, memory profile ổn định và tích hợp mượt mà với `echo-swagger`. |
| **ADR 03** | **In-Memory EventBus (`messaging.MemoryBus`) & Modular Monolith** | Apache Kafka KRaft / Microservice IPC mạng | Kafka KRaft tiêu tốn ~1.8GB RAM VPS, độ trễ serialize mạng và gánh nặng vận hành cluster. In-Memory EventBus kết hợp cùng Transactional Outbox trong tiến trình Monoservice duy nhất mang lại hiệu năng tối đa (độ trễ micro-giây), zero event loss và tiết kiệm tài nguyên hạ tầng. |
| **ADR 04** | **Explicit Manual DI** | Google Wire | Google Wire cần chạy lệnh sinh code `wire_gen.go` mỗi khi đổi dependency, dễ gãy CI/CD. Manual DI (`services/*/module/module.go`, chạy qua `pkg/core/app`) hoàn toàn minh bạch, dễ debug và tường minh luồng khởi tạo. |
| **ADR 05** | **Single Consolidated Baseline Migration (`000001_init.up.sql`)** | Multi-file incremental migrations rời rạc | Gom toàn bộ 17 bảng dữ liệu và indexes (bao gồm partial index cho ví mặc định và cột phí rút tiền) vào một baseline duy nhất giúp đơn giản hóa quá trình bootstrap môi trường mới, tránh phân mảnh schema và tối ưu kiểm soát tính toàn vẹn (checksum). |

---

## 🛠️ 4. Thiết lập hạ tầng & Vận hành (Infrastructure Setup)

### 4.1. Bảng phân bổ cổng kết nối (Port Allocation Matrix)

| Dịch vụ | Container Name / Runner | Port Host | Port Nội bộ | Mục đích & Ghi chú |
|---|---|---|---|---|
| **Nginx Ingress** | `zentrix-ingress` | `8000` | `8000` | Điểm tiếp nhận API duy nhất từ bên ngoài (Reverse Proxy & Rate Limit) |
| **Zentrix Monoservice** | `zentrix-server` (Docker) / `cmd/server` (host) | `8080` | `8080` | Hợp nhất 5 module: Auth, Wallet, Broker, Payout, Notification |
| **Database Migration** | `zentrix-migrate` (Docker init) | - | - | Tự động áp dụng baseline migration 17 bảng khi start Compose |
| **PostgreSQL 16** | `zentrix-postgres` | `5433` | `5432` | Cơ sở dữ liệu chính (DB: `zentrix`, User: `admin`) |
| **Redis 7** | `zentrix-redis` | `6379` | `6379` | Session, Cache và Token Blacklist |
| **Prometheus** | `zentrix-prometheus`| `9090` | `9090` | Thu thập metrics từ `:8080/metrics` của Monoservice |
| **Alertmanager** | `zentrix-alertmanager`| `9093` | `9093` | Xử lý và gửi cảnh báo theo rules định nghĩa |
| **Broker Simulator** | `broker-sim` | `9100` | `9100` | Giả lập sàn đối tác (SSO OIDC, Webhook HMAC, Statements) |

> 💡 *Ghi chú debug:* Các cổng độc lập `:8081` (wallet-svc), `:8082` (broker-svc), `:8083` (payout-svc), `:8084` (notification-svc) chỉ kích hoạt khi lập trình viên chạy riêng lẻ từng service trong môi trường local debug.

### 4.2. Giám sát & Cảnh báo thời gian thực (Prometheus Alerting)
Hạ tầng tích hợp sẵn bộ quy tắc cảnh báo tại `monitoring/prometheus/production-alerts.yml`:
- **Độ sẵn sàng dịch vụ (`ServiceUnavailable`)**: Cảnh báo critical khi monoservice mất kết nối scrape quá 3 phút.
- **Tỷ lệ lỗi 5xx (`ServiceHighErrorRate`)**: Cảnh báo khi tỷ lệ lỗi HTTP 5xx vượt 5% trong 10 phút.
- **Độ trễ phản hồi P99 (`ServiceHighLatencyP99`)**: Cảnh báo khi 99% request có độ trễ vượt ngưỡng 1.0 giây.
- **Tắc nghẽn Outbox (`OutboxBacklogHigh` & `OutboxOldestMessageStale`)**: Cảnh báo khi còn trên 1,000 bản ghi pending hoặc bản ghi cũ nhất chưa dispatch quá 5 phút.
- **Rò rỉ tài nguyên (`GoroutineLeakSuspected` & `ServiceMemoryHigh`)**: Cảnh báo khi goroutines > 5,000 hoặc RSS memory > 1 GiB.
- **Bảo toàn dữ liệu (`NegativeWalletBalanceDetected`)**: Cảnh báo critical ngay lập tức nếu phát hiện tài khoản có số dư âm trái quy tắc.

### 4.3. Hướng dẫn khởi chạy & Vận hành (Runbook)

#### 🚀 Cách 1: Khởi chạy trọn gói bằng Docker Compose (Khuyến nghị cho Staging / Deployment)
Toàn bộ hệ thống (Postgres, Redis, Migrate init-container, Monoservice, Nginx Ingress, Prometheus, Alertmanager) được đóng gói và khởi chạy chỉ bằng **1 lệnh duy nhất**:

```bash
# Tạo RSA keys cho JWT nếu chưa có
make jwt-keys

# Build & khởi chạy toàn bộ cụm container
make compose-up
# (Hoặc: docker compose up -d --build)
```

Các lệnh quản trị tiện ích đi kèm:
```bash
make compose-ps            # Xem trạng thái các container
make compose-logs          # Xem log realtime của toàn bộ hệ thống
make compose-logs-server   # Xem riêng log của zentrix-server
make test-e2e              # Chạy kịch bản kiểm thử nghiệm thu E2E tự động
make compose-down          # Dừng và giải phóng toàn bộ container
```

---

#### 💻 Cách 2: Khởi chạy Hybrid / Local Development (Chạy server trên máy host)

##### Bước 1: Khởi động các dịch vụ phụ trợ
Khởi chạy Postgres, Redis và Nginx Ingress trong Docker:
```bash
make run-infra
# Kiểm tra: docker compose ps
```

##### Bước 2: Chạy Database Migration
Thực thi migration áp dụng baseline 17 bảng:
```bash
make migrate
```

##### Bước 3: Khởi tạo cặp khóa JWT (RS256)
```bash
make jwt-keys
```
Sinh cặp khóa RSA 2048-bit tại `.keys/jwt_private.pem` và `.keys/jwt_public.pem`.

##### Bước 4: Khởi chạy Zentrix Monoservice trên Host
Khởi động toàn bộ 5 modules nghiệp vụ trên cổng `:8080`:
```bash
make run-server
# Hoặc: go run ./cmd/server
```

---

#### 🔨 Hướng dẫn Biên dịch & Tối ưu dung lượng (Build & Compilation)

Mọi lệnh build đều đã được cấu hình mặc định cờ tối ưu hóa kích thước (`-trimpath -ldflags="-s -w -buildid="` và `CGO_ENABLED=0`), giảm tới 25% kích thước file:

```bash
# 1. Biên dịch local bằng Go toolchain của máy host (kết quả xuất ra thư mục bin/)
make build-server          # Chỉ build zentrix-server (monoservice)
make build                 # Build toàn bộ 8 binaries (services, migrate, simulator)

# 2. Biên dịch qua Docker-as-a-Compiler (BuildKit Output - Không cần cài Go trên máy host)
make docker-compile        # Build & xuất các binary cốt lõi (server, migrate, broker-sim) ra bin/
make docker-compile-all    # Build & xuất toàn bộ 8 binaries ra bin/
```

---

#### 🧪 Hướng dẫn Kiểm thử & Chất lượng mã nguồn (Testing & Quality Gates)

##### 1. Chạy Unit & Integration Tests:
```bash
# Chạy toàn bộ test suite của cả 10 modules trong workspace
make test

# Hoặc chỉ chạy riêng test suite của Zentrix Monoservice
make test-server

# Chạy kiểm thử tích hợp E2E live (yêu cầu server đang chạy trên :8000 hoặc :8080)
make test-e2e
```

##### 2. Kiểm tra chất lượng mã nguồn & Phân tích tĩnh:
```bash
# Kiểm tra go vet cho toàn bộ workspace
make lint

# Chạy phân tích tĩnh chuyên sâu Gohawk (phát hiện rò rỉ goroutine, rò rỉ DB/context, deadlock lockorder)
make hawk

# Chạy toàn bộ các bước kiểm tra phân tích tĩnh
make lint-all
```

##### 💡 Gohawk Cheatsheet & Hướng dẫn xử lý cho Developer:
```bash
# Xem danh sách tất cả analyzers và nhóm phân loại
gohawk list

# Tra cứu tài liệu và quy chuẩn của từng rule cụ thể
gohawk doc lockorder
gohawk doc cancellationownership

# Bỏ qua (suppress) một analyzer khi cần thiết (ví dụ deferinloop)
make hawk HAWK_FLAGS="-disable=deferinloop"

# Chỉ quét riêng nhóm concurrency hoặc resources
make hawk HAWK_FLAGS="-enable-groups=concurrency"
```
