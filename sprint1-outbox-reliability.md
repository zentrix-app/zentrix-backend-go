# Sprint 1 Plan: Outbox & Event Reliability Hardening

**Task Slug:** `sprint1-outbox-reliability`  
**Status:** Completed (Phase 4 Done, Verified)  
**Primary Agent:** `backend-specialist`  
**Target:** Eliminate event loss, fix Transactional Outbox disconnection with `MemoryBus`, and add Outbox to `broker-svc`.

---

## 1. Context & Root Cause Analysis

### 1.1 Root Cause 1: Asynchronous Fire-and-Forget in `MemoryBus`
- In [pkg/core/messaging/memory.go](file:///home/dev/orca/workspaces/zentrix-backend-go/dev/pkg/core/messaging/memory.go#L33-L55), `MemoryBus.Publish` spawns detached goroutines (`go func() ...`) for every subscriber and immediately returns `nil`.
- In [pkg/core/database/outbox.go](file:///home/dev/orca/workspaces/zentrix-backend-go/dev/pkg/core/database/outbox.go#L182-L194), `OutboxWorker` checks `if o.err == nil` and marks the message as `PUBLISHED`.
- If a subscriber fails (e.g. database timeout, deadlock, transient connection issue), the error is logged and discarded by `MemoryBus.dispatch`. Because the message was already marked `PUBLISHED` in PostgreSQL, it will never be retried.

### 1.2 Root Cause 2: Missing Transactional Outbox in `broker-svc`
- In [services/broker-svc/internal/service/processor.go](file:///home/dev/orca/workspaces/zentrix-backend-go/dev/services/broker-svc/internal/service/processor.go#L386-L398), trade lines and clawbacks from webhooks/statements are published directly to RAM bus without writing to `outbox_messages`.
- If the server restarts during processing, in-flight rebate events in RAM are dropped, causing missing commissions for users.

---

## 2. Architecture & Design Specification (Phase 3 Solutioning)

```mermaid
flowchart TD
    subgraph Current["Current Flow (Flawed)"]
        W1[OutboxWorker] -->|1. Publish| MB1[MemoryBus]
        MB1 -->|2. go dispatch| Sub1[Subscriber]
        MB1 -->|3. Return nil immediately| W1
        W1 -->|4. Mark PUBLISHED in DB| DB1[(PostgreSQL)]
        Sub1 -.->|5. Fails asynchronously| Loss[Error dropped, Message never retried]
    end

    subgraph Hardened["Hardened Flow (Sprint 1)"]
        W2[OutboxWorker] -->|1. Publish| MB2["MemoryBus (Sync Mode)"]
        MB2 -->|2. Execute Handler synchronously| Sub2[Subscriber]
        Sub2 -->|3a. Return Success| MB2
        Sub2 -.->|3b. Return Error| MB2
        MB2 -->|4a. Return nil| W2
        MB2 -.->|4b. Propagate Error| W2
        W2 -->|5a. Mark PUBLISHED| DB2[(PostgreSQL)]
        W2 -.->|5b. Increment retry_count, keep PENDING| DB2
    end
```

### 2.1 Component Contracts

#### A. `MemoryBus` Synchronous Mode
```go
type MemoryBusOption func(*MemoryBus)

func WithSyncDispatch(sync bool) MemoryBusOption

// In Sync Mode:
// - Publish iterates handlers and executes them synchronously
// - Any error returned by a handler is returned by Publish
// - If multiple handlers exist, errors are aggregated using errors.Join
```

#### B. `broker-svc` Outbox Integration
```go
// Store or Processor holds outboxRepo database.OutboxRepository
// In p.trade() and p.clawback():
// Instead of direct publish, write OutboxMessage to outbox_messages within txCtx
// broker-svc module starts database.NewOutboxWorker(contracts.ServiceBroker, ...)
```

---

## 3. Detailed Task Breakdown

| # | Task | Affected Files | Verification Criteria | Status |
|---|---|---|---|---|
| **1.1** | Add `WithSyncDispatch` and `WithHandlerTimeout` options to `MemoryBus` | `pkg/core/messaging/memory.go` | Unit tests verify error propagation from subscriber to `Publish`. | ✅ Done |
| **1.2** | Write unit tests for synchronous error return, timeout & panic recovery | `pkg/core/messaging/memory_test.go` | 100% test pass on sync & async modes. | ✅ Done |
| **1.3** | Implement `SaveBatch` in `OutboxRepository` using `pgx.Batch` | `pkg/core/database/outbox.go`, `database_test.go` | Batch insert in one network round trip with fallback. | ✅ Done |
| **1.4** | Inject `OutboxRepository` into `broker-svc` Processor & Statement Ingestion | `services/broker-svc/internal/service/processor.go`, `processor_test.go` | Trades save to `outbox_messages` atomically in batch. | ✅ Done |
| **1.5** | Instantiate & run `OutboxWorker` in `broker-svc` module | `services/broker-svc/module/module.go` | Outbox worker claims and publishes rebate events reliably. | ✅ Done |
| **1.6** | Wire `sharedBus` in `cmd/server/main.go` with `WithSyncDispatch(true)` | `cmd/server/main.go` | Monoservice passes all end-to-end integration flows. | ✅ Done |
| **1.7** | Full monorepo test suite pass & binary build verification | `go test ./...`, `go build ./cmd/server` | 100% compile and pass. | ✅ Done |

---

## 4. Verification & Rollback Strategy

- **Verification:**
  1. Unit tests: `go test -v ./pkg/core/messaging/...`
  2. Broker tests: `go test -v ./services/broker-svc/...`
  3. Wallet tests: `go test -v ./services/wallet-svc/...`
  4. Integration test: simulate failing subscriber, assert outbox row stays `PENDING` with incremented `retry_count`.
- **Rollback:**
  - Standard git revert on `feature/modular-monolith-monoservice` branch; no destructive database schema changes needed since `outbox_messages` table already supports arbitrary service topics.
