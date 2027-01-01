# Zentrix Backend (Go)

Modular-monolith backend for the Zentrix affiliate rebate and USDT BEP-20 payout platform. `cmd/server` assembles eight modules (auth, wallet, payout, notification, admin, partner, compliance, and AI); partner broker ingestion lives in the separate [`zentrix-broker`](https://github.com/zentrix-app/zentrix-broker) repository. The workspace uses Go modules, Echo v4, PostgreSQL (`pgx/v5`), and Redis.

## Request and event flow

- Broker trade and clawback data reaches the wallet API through `zentrix-broker`; wallet calculations and balance changes are persisted in PostgreSQL.
- Withdrawal requests and their outbox records are committed atomically. The outbox worker dispatches events through the in-process `messaging.MemoryBus`; payout and notification subscribers handle follow-up work.
- Payout processing signs and broadcasts transactions to BNB Smart Chain and tracks confirmations.

### Trade, rebate and withdrawal

```mermaid
flowchart LR
    Broker["zentrix-broker\n(Webhook / Daily Statement)"] -->|"POST /api/v1/wallet/trades/ingest\nhoặc /trades/clawback"| Wallet["wallet-svc\nNUMERIC(20,6) floor 6 decimals"]
    Wallet --> Split["Phân bổ F0 -> F1 -> F2\n(Phần dư dồn về cấp trên)"]
    Split --> UserReq["User rút USDT BEP-20\n(Phí cố định 0.2 USDT)"]
    UserReq --> Outbox["Outbox Table\n(locked_until lease)"]
    Outbox -->|"withdrawals-requested"| Bus{{"messaging.MemoryBus"}}
    Bus --> Payout["payout-svc\nKý tx từ Hot Wallet"]
    Payout --> Vault["ZentrixRebateVault\n(BSC / Anvil local RPC)"]
    Vault -->|"Poller 15 blocks confirm"| Status["withdrawals-status-updated"]
    Status -->|"COMPLETED / FAILED (refund)"| Wallet & Notify["notification-svc\n(Email / In-App Inbox)"]
```

### Transactional outbox

```mermaid
sequenceDiagram
    autonumber
    actor Client as Người dùng / API Caller
    participant Handler as Wallet HTTP Handler
    participant Service as Wallet Service
    participant DB as PostgreSQL (pgxpool)
    participant Worker as Outbox Worker (Goroutine)
    participant Bus as In-Memory EventBus
    participant Consumer as Payout / Notification Subscriber

    Client->>Handler: POST /api/v1/wallet/withdrawals/request
    Handler->>Service: RequestWithdrawal(ctx, req)
    Note over Service,DB: Mở Database Transaction (txCtx)
    Service->>DB: Khóa bi quan & trừ số dư ví (SELECT ... FOR UPDATE)
    Service->>DB: Tạo bản ghi yêu cầu rút tiền (INSERT INTO withdrawals)
    Service->>DB: Ghi bản ghi sự kiện (INSERT INTO outbox_messages: status='PENDING')
    Note over Service,DB: Commit Transaction đồng thời (Atomicity)
    Service-->>Handler: Phản hồi tạo lệnh thành công (201 Created)
    Handler-->>Client: Trả về Withdrawal ID

    loop Định kỳ mỗi Polling Interval
        Note over Worker,DB: Tx ngắn: Claim batch & gán lease
        Worker->>DB: SELECT ... WHERE status='PENDING' AND (locked_until IS NULL OR locked_until <= NOW()) FOR UPDATE SKIP LOCKED
        Worker->>DB: UPDATE outbox_messages SET locked_until = leaseUntil WHERE id = ANY($ids)
        Note over Worker,DB: Commit Tx giải phóng lock trước khi dispatch
        Worker->>Bus: Dispatch sự kiện vào topic 'withdrawals-requested'
        alt Dispatch EventBus thành công
            Worker->>DB: UPDATE outbox_messages SET status='PUBLISHED', published_at=NOW(), last_error=NULL, locked_until=NULL
        else Dispatch EventBus thất bại
            Worker->>DB: UPDATE outbox_messages SET retry_count=retry_count+1, last_error=..., locked_until=NULL
        end
    end

    Bus->>Consumer: In-process chuyển giao sự kiện với Idempotency Key
```

## Local development

Requirements: Go toolchain, Docker, and the tools used by the selected Make targets.

```bash
make dev          # Prepare local infrastructure, migrate, and run cmd/server (members and trades come from the broker)
make dev-setup    # Prepare infrastructure and data without starting the server
make compose-down # Stop local Compose services
```

For explicit control of the server lifecycle:

```bash
make run-infra
make migrate
make run-server
```

Build and focused quality commands:

```bash
make build          # Build server and migration binaries under bin/
make compile-check  # Compile workspace modules
make test           # Workspace unit tests with race detection
make test-server    # cmd/server tests
make lint           # go vet across workspace modules
```

`make test-pg PG_TEST_DSN=...` runs PostgreSQL integration tests against a migrated test database. `make test-e2e` requires a running local service stack. `make test-e2e-full` starts its own throwaway stack and runs the whole money flow, from a broker trade to a withdrawal on chain; it needs Docker, Foundry and the `zentrix-broker` and `zentrix-contract` repositories next to this one.

## Canonical references

- [Architecture, ADRs, ports, alerts, runbook and CI/CD](docs/operations.md)
- [Business specification](docs/business/user-spec.md)
- [Broker data contract](docs/business/broker-data-contract.md)
- [Database schema](docs/database/schema.md)
- [Admin read API](docs/api/admin-read-api.md)
- [Admin operations API](docs/api/admin-operations-api.md)
- [Access policy](docs/api/access-policy.md)
- [Local Swagger portal](http://127.0.0.1:8080/swagger/index.html) (when the server is running)
