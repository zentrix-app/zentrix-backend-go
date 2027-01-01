# Kiến trúc & vận hành

## 🏛️ 1. Kiến trúc hệ thống (System Architecture)

### 1.1. Sơ đồ kiến trúc tổng thể (Architecture Diagram)

```mermaid
flowchart TB
    subgraph Clients["🌐 Tầng truy cập & Hệ thống bên ngoài"]
        WebUser["Frontend / End-Users"]
        AdminUser["Quản trị viên (Admin 2FA)"]
        BrokerRepo["External Broker Service\n(zentrix-broker)"]
        Blockchain["Mạng lưới Blockchain (BEP-20)"]
    end

    subgraph Gateway["🚪 Ingress Gateway (Nginx + Cloudflare Tunnel)"]
        Ingress["Nginx Ingress (:8000)\n- Leaky Bucket Rate Limiting\n- Reverse Proxy / Blue-Green Upstream\n- X-Request-ID & Real-IP Resolution"]
        Cloudflared["Cloudflare Tunnel (cloudflared)"]
    end

    subgraph Monolith["⚙️ Zentrix Monoservice (:8080) (Modular Monolith)"]
        Server["cmd/server (bin/zentrix-server)\nQuản lý vòng đời qua pkg/core/app\nSwagger Portal (/swagger/index.html)"]
        subgraph Modules["Module nghiệp vụ chính (Echo v4)"]
            AuthMod["auth\n- OIDC Broker SSO\n- Admin 2FA TOTP\n- RS256 JWT Minting\n- Multi-tenant"]
            WalletMod["wallet\n- Trade Ingest & Clawback\n- Cây hoa hồng F0/F1/F2\n- Số dư NUMERIC(20,6)\n- Transactional Outbox & Khóa bi quan"]
            PayoutMod["payout\n- Quản lý lệnh rút tiền crypto\n- Ký giao dịch USDT BEP-20\n- Poller 15 Blocks Confirmation"]
            NotifyMod["notification\n- Gửi email OTP / In-App Inbox\n- Cảnh báo & Event Consumer"]
        end
        EventBus{{"In-Memory EventBus (Zero Kafka)\npkg/core/messaging.MemoryBus"}}
    end

    subgraph StorageMonitoring["💾 Tầng Lưu trữ & Giám sát"]
        Postgres[("PostgreSQL 16 (:5433)\nNative SQL + pgxpool")]
        Redis[("Redis 7 (:6379)\nSession & Token Blacklist")]
        Prometheus["Prometheus v2.51.0 (:9090)\nAlertmanager v0.27.0 (:9093)"]
    end

    Cloudflared --> Ingress
    WebUser -->|HTTPS| Ingress
    AdminUser -->|HTTPS| Ingress
    BrokerRepo -->|Admin/JWT API Ingest| Ingress

    Ingress -->|Reverse Proxy :8080 / :8081-:8082| Server
    Server --> Modules

    Modules -->|Connection Pool| Postgres
    AuthMod & WalletMod -->|State / Cache| Redis

    WalletMod -->|Atomic Outbox Write| Postgres
    WalletMod -.->|Dispatch Outbox Event| EventBus
    PayoutMod -.->|Publish Payout Status| EventBus

    EventBus -.->|In-Process Withdrawal Consumer| PayoutMod
    EventBus -.->|In-Process Notification Consumer| NotifyMod

    PayoutMod <-->|Broadcast & Confirm| Blockchain

    Prometheus -.->|Scrape :8080/metrics| Server
```

### 1.2. Phân chia cấu trúc Monorepo (Flat Idiomatic Go)
Dự án được cấu trúc theo mô hình **Go Workspaces (`go.work`)** gồm các module:
- `cmd/server`: Binary Monoservice thống nhất (`bin/zentrix-server`) vận hành 8 module nghiệp vụ trên cổng `:8080`, kèm `/health` và Swagger Documentation Portal (`/swagger/index.html`).
- `pkg/core`: Thư viện lõi dùng chung (`app` runner, `config`, `database`, `logger`, `middleware`, Telemetry Metrics & Real Latency Histograms, RS256 JWT Security, Transactional Outbox Worker, In-memory EventBus `messaging.MemoryBus`).
- `services/auth-svc`: Module xác thực, OIDC Broker SSO, Admin 2FA TOTP và cấp phát token RS256.
- `services/wallet-svc`: Module kế toán ví, tiếp nhận dữ liệu trade/clawback (`/api/v1/wallet/trades/ingest`, `/api/v1/wallet/trades/clawback`), cây hoa hồng 3 tầng, tính toán rebate, analytics và Transactional Outbox.
- `services/payout-svc`: Module xử lý rút tiền on-chain USDT BEP-20 và background worker giám sát 15 block confirmation.
- `services/notification-svc`: Module gửi thông báo email / OTP và in-app notification inbox qua in-process event.
- `services/admin-svc`: Module chỉ đọc cho trang quản trị (`/api/v1/admin/*`, chỉ admin): sàn, thành viên, lệnh, rút tiền, sao kê, analytics, F1 và hoạt động gần nhất. Xem [`docs/api/admin-read-api.md`](api/admin-read-api.md).
- `services/partner-svc`: API chỉ đọc bằng khóa và webhook gửi ra cho hệ thống của sàn đối tác.
- `services/compliance-svc`: Hồ sơ KYC và yêu cầu hỗ trợ của thành viên.
- `services/ai-svc`: Tóm tắt dòng tiền và chat trên số liệu của wallet (`/api/v1/ai/*`), chỉ đọc.
- `cmd/migrate`: Công cụ CLI thực thi database migration độc lập (`bin/migrate`).
- `migrations`: Bộ mã nguồn SQL migration có checksum (`000001_init.up.sql` với 17 bảng baseline, `000002_user_notifications.up.sql` thêm `user_notifications` — tổng cộng 18 bảng, `000003_outbox_lease.up.sql` bổ sung cột `locked_until` + index lease cho `outbox_messages`, `000004_auto_withdraw_configs.up.sql` thêm bảng cấu hình tự rút, `000005_admin_read_indexes.up.sql` thêm index cho API đọc của admin, `000006` đến `000027` thêm phần vận hành admin, và `000028` đến `000046` thêm đối soát, KYC và API đối tác, xem [mục 14c của `schema.md`](database/schema.md)). `000058` thêm tự động đối soát.

*(Ghi chú: Tầng tích hợp sàn giao dịch và giả lập trước đây — `broker-svc` và `broker-sim` — đã được tách sang repository `zentrix-broker` độc lập. Mỗi service trong `services/` vẫn giữ entrypoint `cmd/main.go` độc lập phục vụ nhu cầu debug hoặc cô lập lỗi module trong môi trường dev).*

---

## ⚡ 2. Cơ chế hoạt động cốt lõi (Operational Mechanisms)

### 2.1. Cơ chế Transactional Outbox Pattern (Lease-Based) & In-Process Event Dispatching
Để loại bỏ triệt để rủi ro **Dual-write Problem** (dữ liệu ghi vào database thành công nhưng lỗi truyền phát làm mất sự kiện, gây sai lệch số dư) và tránh giữ DB transaction/row lock qua external I/O (RPC, SMTP, Telegram), hệ thống triển khai mô hình **Transactional Outbox với short-lived lease (`locked_until`)** kết hợp cùng In-Memory EventBus (`messaging.MemoryBus`):

Sơ đồ: xem [README](../README.md#request-and-event-flow).

- **Nguyên lý bảo đảm**:
  1. Trừ số dư và ghi nhận `outbox_messages` xảy ra trong cùng một transaction `txCtx`.
  2. `OutboxWorker` (`pkg/core/database/outbox.go`) claim batch bằng `FOR UPDATE SKIP LOCKED`, gán lease `locked_until` rồi **commit ngay** để không giữ lock khi thực hiện I/O bên ngoài. Index một phần `ix_outbox_messages_lease` (`000003_outbox_lease.up.sql`) tối ưu truy vấn claim.
  3. Consumer xử lý với cơ chế **Idempotency Guard**: kiểm tra trạng thái trước khi thực thi để bảo đảm tính đúng đắn theo chuẩn *At-least-once Delivery*.

### 2.2. Xác thực và Bảo vệ Gateway (Security & Auth Model)
- **Cơ chế Khóa bất đối xứng RS256**:
  - `auth-svc` nắm giữ Private Key để ký (mint) Access Token và Refresh Token.
  - Các dịch vụ tài nguyên (`pkg/core/middleware`) chỉ giữ Public Key (`AUTH_JWT_PUBLIC_KEY` / `AUTH_JWT_PUBLIC_KEY_FILE`). Việc giải mã và kiểm tra chữ ký diễn ra hoàn toàn stateless mà không cần gọi ngược về `auth-svc`.
- **Cơ chế Phân loại người dùng**:
  - **End-User (Khách hàng)**: Đăng nhập qua OIDC Tenant Broker SSO. Không lưu mật khẩu người dùng cuối trong hệ thống.
  - **Admin (Quản trị viên)**: Đăng nhập bằng Email + Bcrypt password + 2FA TOTP (Google Authenticator).
- **Bảo vệ Gateway qua Nginx Ingress (`infra/nginx/nginx.conf`)**:
  - Rate limiting theo thuật toán Leaky Bucket phân cấp theo IP và endpoint.
  - Route `/api/v1/auth/admin/login` & `/api/v1/auth/(login|sso/authorize|sso/callback|token/refresh)`: Giới hạn nghiêm ngặt chống brute-force mật khẩu, OTP và auth abuse.
  - Route `/api/v1/wallet/(withdrawals|payout-wallets)`: Yêu cầu JWT hợp lệ + Rate-limiting chống spam lệnh rút tiền / đăng ký ví.
  - Route `/swagger`: Hỗ trợ Basic Auth và toggle bật/tắt trên môi trường production qua middleware `pkg/core/middleware/swagger_auth.go`.

### 2.3. Độ chính xác tài chính & Tính toán hoa hồng (Financial Math Precision)
- **Kiểu dữ liệu**: Cột số dư và giao dịch sử dụng `NUMERIC(20,6)` trên PostgreSQL.
- **Quy tắc làm tròn**: Tuyệt đối không dùng số thực `float64` cộng dồn để tránh lỗi sai số dấu phẩy động (floating-point drift). Toàn bộ phép tính chia tỷ lệ hoa hồng làm tròn sàn xuống 6 chữ số thập phân:
  $$\text{Rebate} = \frac{\lfloor x \times 10^6 \rfloor}{10^6}$$
- **Bảo toàn phần dư**: Phần dư thập phân sau phép chia cây hoa hồng 3 cấp ($F_0 \rightarrow F_1 \rightarrow F_2$) luôn được dồn về cho bên chia cấp trên ($F_0$ hoặc $F_1$) để bảo đảm tổng chi trả đúng bằng tổng tiền sàn trích xuất: $\sum Rebate = P$.
- **Cơ chế Clawback (Truy thu hoa hồng)**: Khi sàn hủy giao dịch hoặc phát hiện gian lận, `zentrix-broker` hoặc hệ thống quản trị gọi `/api/v1/wallet/trades/clawback`. Hệ thống cho phép số dư ví âm tạm thời để ghi nhận nợ nếu số dư khả dụng không đủ, đồng thời khóa yêu cầu rút tiền cho đến khi số dư dương trở lại.

### 2.4. Luồng Trade Ingest, Hoa hồng F0/F1/F2 & Vòng đời rút tiền Blockchain

Sơ đồ: xem [README](../README.md#request-and-event-flow).

1. User gửi yêu cầu rút USDT BEP-20 qua `/api/v1/wallet/withdrawals/request` (tỷ giá 1 USD = 1 USDT, phí rút cố định 0.2 USDT).
2. `wallet` trừ số dư khả dụng, ghi nhận Outbox message vào bảng `outbox_messages` trong cùng database transaction.
3. Outbox worker claim theo lease `locked_until` và dispatch sự kiện `withdrawals-requested` vào In-Memory EventBus (`messaging.MemoryBus`).
4. `payout` subscriber nhận sự kiện in-process, xác thực địa chỉ ví EVM hợp lệ và kiểm tra Idempotency.
5. Hot Wallet ký và phát sóng giao dịch lên mạng blockchain BNB Smart Chain (hỗ trợ Anvil local RPC khi dev).
6. Background Poller liên tục kiểm tra trạng thái giao dịch cho đến khi đủ **15 block confirmations**.
7. Khi xác nhận thành công, `payout` phát sự kiện `withdrawals-status-updated` qua EventBus để `wallet` chuyển trạng thái sang `COMPLETED` và `notification` ghi nhận thông báo cho người dùng.

---

## 💡 3. Các quyết định kỹ thuật cốt lõi (ADRs)

| ADR | Lựa chọn kỹ thuật | Phương án thay thế đã bỏ | Lý do & Đánh đổi kiến trúc |
|---|---|---|---|
| **ADR 01** | **Native SQL + `pgx/v5` (`pgxpool.Pool`)** | GORM ORM | GORM sinh query ẩn, reflection chậm, khó kiểm soát connection leak và không tối ưu cho `FOR UPDATE SKIP LOCKED`. `pgx/v5` cho hiệu năng truy vấn tối đa, tường minh và hỗ trợ transaction context (`database.DBTX`) an toàn. |
| **ADR 02** | **Echo v4 Framework** | GoFiber v2 | GoFiber dựa trên `valyala/fasthttp` không tuân thủ chuẩn `net/http` của Go, gây xung đột thư viện đo lường và khó viết integration test. Echo v4 chuẩn `net/http`, memory profile ổn định và tích hợp mượt mà với `echo-swagger`. |
| **ADR 03** | **In-Memory EventBus (`messaging.MemoryBus`) & Modular Monolith** | Apache Kafka KRaft / Microservice IPC mạng | Kafka KRaft tiêu tốn ~1.8GB RAM VPS, độ trễ serialize mạng và gánh nặng vận hành cluster. In-Memory EventBus kết hợp cùng Transactional Outbox trong tiến trình Monoservice duy nhất mang lại hiệu năng tối đa (độ trễ micro-giây), zero event loss và tiết kiệm tài nguyên hạ tầng. |
| **ADR 04** | **Explicit Manual DI** | Google Wire | Google Wire cần chạy lệnh sinh code `wire_gen.go` mỗi khi đổi dependency, dễ gãy CI/CD. Manual DI (`services/*/module/module.go`, chạy qua `pkg/core/app`) hoàn toàn minh bạch, dễ debug và tường minh luồng khởi tạo. |
| **ADR 05** | **Consolidated Baseline + Checksummed SQL Migrations** | ORM AutoMigrate | Gom 17 bảng lõi vào `000001_init.up.sql` và bổ sung có kiểm soát (`000002_user_notifications.up.sql`, `000003_outbox_lease.up.sql`) qua `cmd/migrate` giúp đơn giản hóa bootstrap môi trường mới và kiểm soát tính toàn vẹn schema bằng checksum. |

---

## 🛠️ 4. Thiết lập hạ tầng & Vận hành (Infrastructure Setup)

### 4.1. Bảng phân bổ cổng kết nối (Port Allocation Matrix)

| Dịch vụ | Container Name / Runner | Port Host | Port Nội bộ | Mục đích & Ghi chú |
|---|---|---|---|---|
| **Nginx Ingress** | `zentrix-ingress` | `127.0.0.1:8000` | `8000` | Điểm tiếp nhận API duy nhất từ bên ngoài (Reverse Proxy, Rate Limit, Blue/Green) |
| **Zentrix Monoservice (Blue)** | `zentrix-server-blue` | `127.0.0.1:8081` | `8080` | Slot Blue trong triển khai zero-downtime Blue/Green |
| **Zentrix Monoservice (Green)** | `zentrix-server-green` | `127.0.0.1:8082` | `8080` | Slot Green trong triển khai zero-downtime Blue/Green |
| **Zentrix Host Dev** | `cmd/server` (`make dev` / `make run-server`) | `8080` | `8080` | Monoservice chạy trực tiếp trên host khi phát triển local |
| **Database Migration** | `zentrix-migrate` (Docker init) | - | - | Tự động chạy SQL migrations (`cmd/migrate`) khi khởi tạo Compose |
| **PostgreSQL 16** | `zentrix-postgres` | `127.0.0.1:5433` | `5432` | Cơ sở dữ liệu chính (DB: `zentrix`, User: `admin`) |
| **Redis 7** | `zentrix-redis` | `127.0.0.1:6379` | `6379` | Session, Cache và Token Blacklist |
| **Prometheus** | `zentrix-prometheus` | `127.0.0.1:9090` | `9090` | Thu thập metrics `/metrics` từ Monoservice |
| **Alertmanager** | `zentrix-alertmanager` | `127.0.0.1:9093` | `9093` | Xử lý và gửi cảnh báo (hỗ trợ Telegram alert template) |
| **Anvil (Local EVM)** | `zentrix-anvil` (profile `local`) | `127.0.0.1:8545` | `8545` | Node EVM cục bộ phục vụ test payout BEP-20 |
| **Cloudflare Tunnel** | `zentrix-cloudflared` | - | - | Origin tunnel kết nối lưu lượng HTTPS vào Nginx Ingress |

> 💡 *Ghi chú debug:* Các cổng độc lập `:8080` (`auth-svc`), `:8081` (`wallet-svc`), `:8083` (`payout-svc`), `:8084` (`notification-svc`) chỉ kích hoạt khi lập trình viên chạy riêng lẻ từng service trong môi trường local debug. Môi trường Staging được cô lập riêng tại `docker-compose.staging.yml` (`zentrix-staging-net`).

### 4.2. Giám sát & Cảnh báo thời gian thực (Prometheus Alerting)
Hạ tầng tích hợp sẵn bộ quy tắc cảnh báo tại `monitoring/prometheus/production-alerts.yml` (kèm cấu hình Telegram tại `monitoring/prometheus/alertmanager.telegram.yml`):
- **Độ sẵn sàng dịch vụ (`ServiceUnavailable`)**: Cảnh báo critical khi monoservice mất kết nối scrape quá 3 phút.
- **Tỷ lệ lỗi 5xx (`ServiceHighErrorRate`)**: Cảnh báo khi tỷ lệ lỗi HTTP 5xx vượt 5% trong 10 phút.
- **Độ trễ phản hồi P99 (`ServiceHighLatencyP99`)**: Cảnh báo khi 99% request có độ trễ vượt ngưỡng 1.0 giây.
- **Tắc nghẽn Outbox (`OutboxBacklogHigh` & `OutboxOldestMessageStale`)**: Cảnh báo khi còn trên 1,000 bản ghi pending hoặc bản ghi cũ nhất chưa dispatch quá 5 phút.
- **Payout kẹt (`PayoutStuckPendingHigh`)**: Cảnh báo khi có payout chưa hoàn tất sau hơn 10 phút kể từ lúc phát sóng.
- **Kỳ đối soát chờ duyệt (`BrokerSettlementAwaitingRelease`)**: Cảnh báo khi sàn đã trả đủ tiền của kỳ mà sau 1 giờ vẫn chưa ai duyệt giải ngân.
- **Tiền sàn trả (`BrokerDepositNeedsAttention`, `RealtimeReleaseBlocked`)**: Cảnh báo khi có USDT từ ví chưa đăng ký, không đọc được chain quá 10 phút, hoặc sàn realtime bị dừng vì sao kê lệch.
- **Giám sát bị mù (`InvariantChecksStale`, `OutboxStatsStale`, `MonitoringTargetDown`)**: Cảnh báo khi phép đối soát, số liệu outbox hoặc exporter ngừng cập nhật.
- **Rò rỉ tài nguyên (`GoroutineLeakSuspected` & `ServiceMemoryHigh`)**: Cảnh báo khi goroutines > 5,000 hoặc RSS memory > 1 GiB.
- **Bảo toàn dữ liệu (`NegativeWalletBalanceDetected`)**: Cảnh báo critical ngay lập tức nếu phát hiện tài khoản có số dư âm trái quy tắc.

**Bật đọc tiền sàn trả:** đặt `SETTLEMENT_TREASURY_ADDRESS` (ví của Zentrix, không phải vault hay hot wallet) và `SETTLEMENT_RPC_URL`, rồi khởi động lại server. Node công khai của Binance từ chối `eth_getLogs`; `https://bsc-rpc.publicnode.com` và `https://bsc-testnet-rpc.publicnode.com` dùng được. Hệ thống đọc từ block mới nhất lúc bật, khoản chuyển trước đó phải nhập tay. Tiền về treasury **không tự vào vault**: vẫn phải nạp bằng `fund()`.

### 4.3. Hướng dẫn khởi chạy & Vận hành (Runbook)

#### ⚡ Cách 1: Một lệnh khởi chạy Local Dev đầy đủ (`make dev`)
```bash
# Tự động tạo RSA keys, bật Docker infra (Postgres, Redis, Anvil, Ingress),
# chạy migration, tạo admin local (không seed F0/F1/F2: cây và lệnh chỉ đến từ sàn, dùng broker-sim), kiểm tra/deploy contract trên Anvil và chạy cmd/server (:8080)
make dev

# Hoặc chỉ chuẩn bị hạ tầng + DB + contract mà chưa chạy server:
make dev-setup
```

#### 🚀 Cách 2: Khởi chạy trọn gói bằng Docker Compose
```bash
# Tạo RSA keys cho JWT nếu chưa có
make jwt-keys

# Khởi chạy toàn bộ cụm container (profile local bao gồm Anvil)
make compose-up
# (Hoặc: docker compose --profile local up -d)
```

Các lệnh quản trị tiện ích đi kèm:
```bash
make compose-ps            # Xem trạng thái các container
make compose-logs          # Xem log realtime của toàn bộ hệ thống
make compose-logs-server   # Xem log của server-blue và server-green
make test-e2e              # Chạy kịch bản kiểm thử smoke/monoservice E2E
make test-e2e-full         # Chạy trọn luồng tiền trên stack tạm riêng (không đụng stack đang chạy)
make compose-down          # Dừng và giải phóng toàn bộ container
```

#### 💻 Cách 3: Khởi chạy từng bước thủ công trên Host
```bash
make run-infra             # Bật Docker infra (Postgres, Redis, Anvil, Ingress)
make migrate               # Chạy database migrations (cmd/migrate)
make jwt-keys              # Sinh cặp khóa RSA 2048-bit tại .keys/
make run-server            # Khởi chạy cmd/server trên cổng :8080
```

#### 🔨 Hướng dẫn Biên dịch & Tối ưu dung lượng (Build & Compilation)
Mọi lệnh build đều cấu hình cờ tối ưu kích thước (`-trimpath -ldflags="-s -w -buildid="` và `CGO_ENABLED=0`):
```bash
# 1. Biên dịch local bằng Go toolchain của máy host (kết quả xuất ra bin/)
make build-server          # Chỉ build bin/zentrix-server (monoservice)
make migrate-build         # Chỉ build bin/migrate
make build                 # Build cả 2 binaries cốt lõi (zentrix-server, migrate)
make compile-check         # Kiểm tra biên dịch toàn bộ các modules trong workspace

# 2. Biên dịch qua Docker-as-a-Compiler (BuildKit Output - Không cần cài Go trên máy host)
make docker-compile        # Build & xuất export-bin (zentrix-server, migrate) ra bin/
DOCKER_BUILDKIT=1 docker build --target export-all-bin --output bin/ .  # Xuất cả 6 binaries (monoservice, migrate, 4 services)
```

#### 🧪 Hướng dẫn Kiểm thử & Chất lượng mã nguồn (Testing & Quality Gates)
```bash
# 1. Unit, Contract & Integration Tests
make test                  # Chạy toàn bộ test suite của các modules (có -race)
make test-server           # Chạy test suite riêng của cmd/server
make test-pg PG_TEST_DSN="postgres://admin:adminpassword@localhost:5432/zentrix_test?sslmode=disable"
make test-e2e              # E2E smoke test (yêu cầu server đang chạy trên :8000 hoặc :8080)
make test-e2e-full         # Trọn luồng tiền: lệnh -> đối soát -> rút on-chain. Tự dựng và tự dọn; cần Docker, Foundry, repo zentrix-broker và zentrix-contract nằm cạnh

# 2. Kiểm tra chất lượng mã nguồn & Phân tích tĩnh
make lint                  # Chạy go vet cho toàn bộ workspace
make hawk                  # Phân tích tĩnh Gohawk (goroutine leaks, resource leaks, lockorder)
make lint-all              # Chạy cả make lint và make hawk
make swagger               # Cập nhật tài liệu Swagger cho cả 8 services
```

##### 💡 Gohawk Cheatsheet cho Developer
```bash
gohawk list                                  # Xem tất cả analyzers
gohawk doc lockorder                         # Tra cứu quy chuẩn rule lockorder
gohawk doc cancellationownership             # Tra cứu rule cancellationownership
make hawk HAWK_FLAGS="-disable=deferinloop"  # Suppress analyzer khi cần
make hawk HAWK_FLAGS="-enable-groups=concurrency"
```

#### 🔑 User của database

Production và staging không cho service đăng nhập bằng superuser. `scripts/postgres/apply-roles.sh` tạo và cấp lại quyền sau mỗi lần migration:

| User | Dùng bởi | Quyền |
|---|---|---|
| `admin` (`DB_USER`) | Migration, backup, người vận hành | Superuser |
| `zentrix_app` | `zentrix-server` | Đọc và ghi dữ liệu. Không đổi schema, không `TRUNCATE`, không sửa `admin_audit_logs` và `schema_migrations` |
| `zentrix_broker` | `broker-svc` | Ghi các bảng nạp lệnh và sao kê, xoá khách test của sàn giả lập. Không đọc mật khẩu, không đổi số dư khả dụng |
| `zentrix_monitor` | `postgres-exporter` | Chỉ đọc số liệu thống kê |

Mật khẩu nằm trong `.env` trên VPS: `DB_APP_USER`, `DB_APP_PASSWORD`, `DB_BROKER_PASSWORD`, `DB_MONITOR_USER`, `DB_MONITOR_PASSWORD`. `broker-svc` đọc `DB_USER` và `DB_PASSWORD` trong `.env` của riêng nó, nên đổi `DB_BROKER_PASSWORD` thì phải đổi cả hai nơi. Khi `broker-svc` dùng thêm bảng, thêm quyền vào `scripts/postgres/roles.sql` trước.

#### 🗑️ Xoá toàn bộ dữ liệu người dùng trên Production
Xoá thành viên, cây đại lý, lệnh, hoa hồng, ví, lệnh rút, đối soát, hoá đơn của **mọi sàn** và khách của trang sàn. **Không sao lưu, không hoàn tác được.** Giữ admin và nhật ký admin, sàn và kết nối sàn, API key, webhook, gói dịch vụ, cờ tính năng, cấu hình email. Trang ngừng phục vụ trong lúc chạy.

```bash
ssh <server> 'bash -s'          < scripts/wipe-production-data.sh   # chỉ đếm
ssh <server> 'bash -s -- --yes' < scripts/wipe-production-data.sh   # xoá
```

- Không có SSH thì chạy workflow **Wipe Production Data** từ `main`: để trống ô `confirm` là chỉ đếm, gõ `DELETE` là xoá.
- Script dừng và không xoá gì khi còn lệnh rút hoặc lệnh trả tiền chưa xong, hoặc khi gặp bảng nó chưa biết. Thêm bảng mới thì xếp bảng đó vào một trong hai danh sách trong script.
- Sau khi xoá, mỗi sàn cần được xếp lại F0 thì lệnh mới có người nhận hoa hồng. Sàn ngoài có thể gửi lại dữ liệu cũ qua webhook hoặc sao kê.
- Tiền đã chuyển trên blockchain không đổi.

---

## 🔄 5. CI/CD & Tài liệu tham khảo

- **CI Pipeline (`.github/workflows/ci.yml`)**: Tự động chạy khi push/PR vào `main` và `dev` (`lint`, `build`, `hawk`, `unit-tests`, `postgres-integration-tests`). PR từ `dev` sang `main` không chạy lại vì commit đó đã được CI kiểm tra khi push lên `dev`.
- **Auto-Deploy Staging (`.github/workflows/deploy-staging.yml`)**: Tự động build image `zentrix-server` & `zentrix-migrate` lên GHCR và triển khai lên Staging VPS (`scripts/deploy-staging.sh`) khi CI trên nhánh `dev` pass.
- **Auto-Deploy Production Blue/Green (`.github/workflows/deploy-production.yml`)**: Tự động build image & triển khai zero-downtime Blue/Green lên Production VPS (`scripts/deploy.sh`) khi push tag `v*` hoặc chạy thủ công. Chỉ deploy khi CI của đúng commit đó đã pass; nếu CI đang chạy thì chờ tối đa 20 phút. Nội dung code phải đã chạy trên staging: mỗi lần deploy staging thành công gắn tag `staging-ok-<tree>` cho image, và workflow này dừng nếu không thấy tag đó. Trường hợp khẩn cấp thì chạy thủ công với `skip_staging_check`.
- **Security Hygiene (`.github/workflows/security-hygiene.yml`)**: Kiểm tra bảo mật & hygiene tự động cho repository.
- **Tech Radar (`.github/workflows/tech-radar.yml`)**: Thu thập context & phân tích kỹ thuật định kỳ qua `scripts/tech-radar/`.
