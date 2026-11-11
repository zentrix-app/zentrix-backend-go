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

    subgraph Gateway["🚪 API Gateway (Kong v3.x)"]
        Kong["Kong API Gateway (:8000 / :8001)\n- Rate Limiting (Redis-backed)\n- RS256 JWT Token Verification\n- HMAC Webhook Routing\n- X-Request-ID Correlation"]
    end

    subgraph Microservices["⚙️ Tầng Dịch vụ (Echo v4 Monorepo)"]
        AuthSvc["auth-svc (:8080)\n- OIDC Broker SSO\n- Admin 2FA TOTP\n- RS256 JWT Minting\n- Multi-tenant Management"]
        WalletSvc["wallet-svc (:8081)\n- Cây hoa hồng F0/F1/F2\n- Quản lý số dư NUMERIC(20,6)\n- Transactional Outbox\n- Khóa bi quan (Pessimistic Lock)"]
        BrokerSvc["broker-svc (:8082)\n- HMAC-SHA256 Webhook Ingestion\n- Statement Pull & Reconcile\n- Standardized Data Contracts"]
        PayoutSvc["payout-svc (:8083)\n- Quản lý lệnh rút tiền crypto\n- Ký giao dịch USDT BEP-20\n- Poller 15 Blocks Confirmation"]
        NotifySvc["notification-svc (:8084)\n- Gửi email OTP / Cảnh báo\n- Event Consumer"]
    end

    subgraph DataMessaging["💾 Tầng Lưu trữ, Hàng đợi & Giám sát"]
        Postgres[("PostgreSQL 16 (:5433)\nNative SQL + pgxpool\n17 bảng dữ liệu tập trung")]
        Redis[("Redis 7 (:6379)\nKong Rate Limiting\nSession & Token Blacklist")]
        Kafka{{"Apache Kafka KRaft 3.9 (:9094)\n- broker.rebate-events\n- notification-events\n- withdrawals-requested\n- withdrawals-status-updated"}}
        Prometheus["Prometheus v2.51.0 (:9090)\nAlertmanager v0.27.0 (:9093)"]
    end

    WebUser -->|HTTPS| Kong
    AdminUser -->|HTTPS| Kong
    Brokers -->|Webhook HMAC| Kong

    Kong -->|Reverse Proxy / Auth| AuthSvc
    Kong -->|Reverse Proxy / RateLimit| WalletSvc
    Kong -->|Reverse Proxy / Raw Ingest| BrokerSvc
    Kong -->|Reverse Proxy| PayoutSvc
    Kong -->|Reverse Proxy| NotifySvc

    AuthSvc & WalletSvc & BrokerSvc & PayoutSvc & NotifySvc -->|Connection Pool| Postgres
    AuthSvc & WalletSvc -->|State / Cache| Redis

    WalletSvc -->|Atomic Outbox Write| Postgres
    WalletSvc -.->|Publish Outbox Event| Kafka
    BrokerSvc -.->|Publish Rebate Event| Kafka
    PayoutSvc -.->|Publish Payout Status| Kafka

    Kafka -.->|Rebate Consumer| WalletSvc
    Kafka -.->|Withdrawal Consumer| PayoutSvc
    Kafka -.->|Notification Consumer| NotifySvc
    PayoutSvc <-->|Broadcast & Confirm| Blockchain

    Prometheus -.->|Scrape /metrics| AuthSvc & WalletSvc & BrokerSvc & PayoutSvc & NotifySvc
```

### 1.2. Phân chia cấu trúc Monorepo (Flat Idiomatic Go)
Dự án được cấu trúc theo mô hình **Go Workspaces (`go.work`)** gồm 9 modules vật lý:
- `pkg/core`: Thư viện lõi dùng chung (Telemetry Metrics & Real Latency Histograms, RS256 JWT Security, Transactional Outbox Worker, Kafka Producer/Consumer với Retry).
- `services/auth-svc`: Dịch vụ xác thực, OIDC Broker SSO, Admin 2FA TOTP và cấp phát token RS256.
- `services/wallet-svc`: Dịch vụ kế toán ví, cây hoa hồng 3 tầng, tính toán rebate và cơ chế Transactional Outbox.
- `services/broker-svc`: Dịch vụ tiếp nhận dữ liệu giao dịch từ sàn (Webhook HMAC-SHA256 và Daily Statement Pull).
- `services/payout-svc`: Dịch vụ xử lý rút tiền on-chain BEP-20 và background worker giám sát 15 block confirmation.
- `services/notification-svc`: Dịch vụ gửi email thông báo OTP qua event-driven.
- `cmd/migrate`: Công cụ CLI thực thi database migration độc lập.
- `migrations`: Bộ mã nguồn SQL migration đơn nhất (Single Baseline).
- `tools/broker-sim`: Giả lập sàn giao dịch đối tác phục vụ local development và integration test.

---

## ⚡ 2. Cơ chế hoạt động cốt lõi (Operational Mechanisms)

### 2.1. Cơ chế Transactional Outbox Pattern & Event Streaming
Để loại bỏ triệt để rủi ro **Dual-write Problem** (dữ liệu ghi vào database thành công nhưng lỗi mạng làm mất sự kiện Kafka, gây sai lệch số dư), hệ thống triển khai chặt chẽ mô hình **Transactional Outbox**:

```mermaid
sequenceDiagram
    autonumber
    actor Client as Người dùng / API Caller
    participant Handler as Wallet HTTP Handler
    participant Service as Wallet Service
    participant DB as PostgreSQL (pgxpool)
    participant Worker as Outbox Worker (Goroutine)
    participant Kafka as Kafka KRaft (Topic)
    participant Consumer as Payout / Event Consumer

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
        Worker->>Kafka: Publish sự kiện vào topic 'withdrawals-requested'
        alt Gửi Kafka thành công
            Worker->>DB: UPDATE outbox_messages SET status='published', published_at=NOW()
        else Gửi Kafka thất bại
            Worker->>DB: Tăng retry_count, tính toán exponential backoff
        end
    end

    Kafka->>Consumer: Tiêu thụ sự kiện với Idempotency Key
```

- **Nguyên lý bảo đảm**:
  1. Trừ số dư và ghi nhận `outbox_messages` xảy ra trong cùng một transaction `txCtx`.
  2. `OutboxWorker` độc lập sử dụng câu lệnh `SELECT ... FOR UPDATE SKIP LOCKED` để cho phép scale nhiều worker replica chạy song song mà không tranh chấp lock hay gửi trùng lặp.
  3. Consumer xử lý với cơ chế **Idempotency Guard**: kiểm tra trạng thái trước khi thực thi để bảo đảm tính đúng đắn theo chuẩn *At-least-once Delivery*.

### 2.2. Xác thực và Bảo vệ Gateway (Security & Auth Model)
- **Cơ chế Khóa bất đối xứng RS256**:
  - `auth-svc` nắm giữ Private Key để ký (mint) Access Token và Refresh Token.
  - Kong API Gateway và các dịch vụ khác (`pkg/core/middleware`) chỉ giữ Public Key (`DECK_ZENTRIX_JWT_PUBLIC_KEY`). Việc giải mã và kiểm tra chữ ký diễn ra hoàn toàn stateless tại Gateway mà không cần gọi ngược về `auth-svc`.
- **Cơ chế Phân loại người dùng**:
  - **End-User (Khách hàng)**: Đăng nhập qua OIDC Tenant Broker SSO. Không lưu mật khẩu người dùng cuối trong hệ thống.
  - **Admin (Quản trị viên)**: Đăng nhập bằng Email + Bcrypt password + 2FA TOTP (Google Authenticator).
- **Bảo vệ Gateway qua Kong**:
  - Route `/api/v1/auth/admin/login`: Bắt buộc giới hạn IP nghiêm ngặt (5 request/phút, 30 request/giờ) chống brute-force mật khẩu và OTP.
  - Route `/api/v1/brokers/webhooks`: Bỏ qua xác thực JWT, yêu cầu header chữ ký `X-Zentrix-Signature` (HMAC-SHA256 với Secret Key của từng sàn), giới hạn payload 10MB.
  - Route `/api/v1/wallet/withdrawals`: Yêu cầu JWT token hợp lệ + Rate-limiting 10 req/phút theo consumer.

### 2.3. Độ chính xác tài chính & Tính toán hoa hồng (Financial Math Precision)
- **Kiểu dữ liệu**: Cột số dư và giao dịch sử dụng `NUMERIC(20,6)` trên PostgreSQL.
- **Quy tắc làm tròn**: Tuyệt đối không dùng số thực `float64` cộng dồn để tránh lỗi sai số dấu phẩy động (floating-point drift). Toàn bộ phép tính chia tỷ lệ hoa hồng làm tròn sàn xuống 6 chữ số thập phân:
  $$\text{Rebate} = \frac{\lfloor x \times 10^6 \rfloor}{10^6}$$
- **Bảo toàn phần dư**: Phần dư thập phân sau phép chia cây hoa hồng 3 cấp ($F_0 \rightarrow F_1 \rightarrow F_2$) luôn được dồn về cho bên chia cấp trên ($F_0$ hoặc $F_1$) để bảo đảm tổng chi trả đúng bằng tổng tiền sàn trích xuất: $\sum Rebate = P$.
- **Cơ chế Clawback (Truy thu hoa hồng)**: Khi sàn hủy giao dịch hoặc phát hiện gian lận, sàn gửi yêu cầu clawback. Hệ thống cho phép số dư ví âm tạm thời để ghi nhận nợ nếu số dư khả dụng không đủ, đồng thời khóa yêu cầu rút tiền cho đến khi số dư dương trở lại.

### 2.4. Vòng đời rút tiền Blockchain (Payout Lifecycle)
1. User gửi yêu cầu rút USDT BEP-20 (tỷ giá 1 USD = 1 USDT, phí rút cố định 0.2 USDT).
2. `wallet-svc` trừ số dư khả dụng, ghi nhận Outbox message.
3. `payout-svc` nhận sự kiện từ Kafka, xác thực địa chỉ ví EVM hợp lệ và kiểm tra Idempotency.
4. Hot Wallet ký và phát sóng giao dịch lên mạng blockchain BNB Smart Chain.
5. Background Poller liên tục kiểm tra trạng thái giao dịch cho đến khi đủ **15 block confirmations**.
6. Khi xác nhận thành công, `payout-svc` bắn sự kiện `withdrawals-status-updated` sang Kafka để `wallet-svc` chuyển trạng thái sang `COMPLETED`.

---

## 💡 3. Các quyết định kỹ thuật cốt lõi (ADRs)

| ADR | Lựa chọn kỹ thuật | Phương án thay thế đã bỏ | Lý do & Đánh đổi kiến trúc |
|---|---|---|---|
| **ADR 01** | **Native SQL + `pgx/v5` (`pgxpool.Pool`)** | GORM ORM | GORM sinh query ẩn, reflection chậm, khó kiểm soát connection leak và không tối ưu cho `FOR UPDATE SKIP LOCKED`. `pgx/v5` cho hiệu năng truy vấn tối đa, tường minh và hỗ trợ transaction context (`database.DBTX`) an toàn. |
| **ADR 02** | **Echo v4 Framework** | GoFiber v2 | GoFiber dựa trên `valyala/fasthttp` không tuân thủ chuẩn `net/http` của Go, gây xung đột thư viện đo lường và khó viết integration test. Echo v4 chuẩn `net/http`, memory profile ổn định và tích hợp mượt mà với `echo-swagger`. |
| **ADR 03** | **Apache Kafka KRaft 3.9** | Kafka + ZooKeeper | KRaft tích hợp sẵn quorum controller trực tiếp trong Kafka broker, loại bỏ sự phụ thuộc vào cụm ZooKeeper riêng biệt, giảm 50% tài nguyên hạ tầng và tránh lệch metadata. |
| **ADR 04** | **Explicit Manual DI** | Google Wire | Google Wire cần chạy lệnh sinh code `wire_gen.go` mỗi khi đổi dependency, dễ gãy CI/CD. Manual DI (`services/*/module/module.go`, chạy qua `pkg/core/app`) hoàn toàn minh bạch, dễ debug và tường minh luồng khởi tạo. |
| **ADR 05** | **Baseline Migration (`000001_init.up.sql`) + incremental files** | Sửa trực tiếp baseline | `000001` gom toàn bộ 17 bảng cho môi trường mới. Sau khi đã chạy trên một DB, baseline bị đóng băng (runner kiểm tra checksum); thay đổi schema tiếp theo dùng file `000002+` qua `cmd/migrate`. |

---

## 🛠️ 4. Thiết lập hạ tầng & Vận hành (Infrastructure Setup)

### 4.1. Bảng phân bổ cổng kết nối (Port Allocation Matrix)

| Dịch vụ | Container Name | Port Host | Port Nội bộ | Mục đích & Ghi chú |
|---|---|---|---|---|
| **Kong Gateway (Proxy)** | `zentrix-kong` | `8000` | `8000` | Điểm tiếp nhận API duy nhất từ bên ngoài |
| **Kong Gateway (Admin)** | `zentrix-kong` | `8001` | `8001` | Quản trị cấu hình Kong declarative (decK) |
| **PostgreSQL 16** | `zentrix-postgres` | `5433` | `5432` | Cơ sở dữ liệu chính (DB: `zentrix`, User: `admin`) |
| **Redis 7** | `zentrix-redis` | `6379` | `6379` | Cache rate-limit của Kong và Blacklist token |
| **Kafka KRaft Broker** | `zentrix-kafka` | `9094` | `9092` | Event Streaming KRaft không ZooKeeper |
| **Prometheus** | `zentrix-prometheus`| `9090` | `9090` | Thu thập metrics từ `/metrics` của 5 microservices |
| **Alertmanager** | `zentrix-alertmanager`| `9093` | `9093` | Xử lý và gửi cảnh báo theo rules định nghĩa |
| **Broker Simulator** | `broker-sim` | `9100` | `9100` | Giả lập sàn đối tác (SSO OIDC, Webhook HMAC, Statements) |
| **auth-svc** | Microservice | `8080` | `8080` | Dịch vụ định danh và xác thực |
| **wallet-svc** | Microservice | `8081` | `8081` | Dịch vụ ví và hoa hồng |
| **broker-svc** | Microservice | `8082` | `8082` | Dịch vụ tiếp nhận dữ liệu sàn |
| **payout-svc** | Microservice | `8083` | `8083` | Dịch vụ thanh toán on-chain |
| **notification-svc** | Microservice | `8084` | `8084` | Dịch vụ gửi email thông báo |

### 4.2. Giám sát & Cảnh báo thời gian thực (Prometheus Alerting)
Hạ tầng tích hợp sẵn bộ quy tắc cảnh báo tại `monitoring/prometheus/production-alerts.yml`:
- **Độ sẵn sàng dịch vụ (`ServiceUnavailable`)**: Cảnh báo critical khi bất kỳ microservice nào mất kết nối scrape quá 3 phút.
- **Tỷ lệ lỗi 5xx (`ServiceHighErrorRate`)**: Cảnh báo khi tỷ lệ lỗi HTTP 5xx vượt 5% trong 10 phút.
- **Độ trễ phản hồi P99 (`ServiceHighLatencyP99`)**: Cảnh báo khi 99% request có độ trễ vượt ngưỡng 1.0 giây.
- **Tắc nghẽn Outbox (`OutboxBacklogHigh` & `OutboxOldestMessageStale`)**: Cảnh báo khi còn trên 1,000 bản ghi pending hoặc bản ghi cũ nhất chưa gửi quá 5 phút.
- **Rò rỉ tài nguyên (`GoroutineLeakSuspected` & `ServiceMemoryHigh`)**: Cảnh báo khi goroutines > 5,000 hoặc RSS memory > 1 GiB.
- **Bảo toàn dữ liệu (`NegativeWalletBalanceDetected`)**: Cảnh báo critical ngay lập tức nếu phát hiện tài khoản có số dư âm trái quy tắc.

### 4.3. Hướng dẫn khởi chạy từng bước (Step-by-Step Runbook)

#### Bước 1: Khởi động cụm hạ tầng qua Docker Compose
```bash
docker compose up -d
```
Kiểm tra các container đã sẵn sàng và healthy:
```bash
docker compose ps
```

#### Bước 2: Chạy Database Migration
Thực thi CLI `cmd/migrate` để tạo toàn bộ 17 bảng dữ liệu và indexes:
```bash
make migrate
# Hoặc tự build và chạy CLI
make migrate-build
```

#### Bước 3: Đồng bộ cấu hình Kong API Gateway (decK)
```bash
make kong-sync
# Hoặc thực hiện thủ công:
export DECK_ZENTRIX_JWT_PUBLIC_KEY="$(cat .keys/jwt_public.pem)"
export DECK_REDIS_HOST=localhost
export DECK_REDIS_PASSWORD=redispass
deck gateway sync --kong-addr http://localhost:8001 infra/kongs/kong.yml
```

#### Bước 4: Chạy kiểm thử toàn bộ hệ thống
```bash
make test
```
*Tất cả unit test, integration test và contract test trên toàn bộ 9 module trong Go Workspace phải vượt qua (PASS) trước khi merge.*

#### Bước 5: Kiểm tra chất lượng mã nguồn & Phân tích tĩnh (Static Analysis & Gohawk)
Hệ thống sử dụng kết hợp `go vet` cho toàn bộ workspace và `gohawk` (symbolic heap concurrency & resource leak analyzer) cho `pkg/core` cùng 5 microservices:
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
