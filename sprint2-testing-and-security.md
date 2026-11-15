# Sprint 2 Plan: Payout Unit Testing, Webhook Hardening & Auth Refresh Security

**Task Slug:** `sprint2-testing-and-security`  
**Status:** Completed (100% Verified)  
**Primary Agent:** `backend-specialist`  
**Target:** 
1. Build comprehensive unit test suite for `payout-svc` with mock repository (reached **87.3% coverage**).
2. Harden broker webhook endpoint with `http.MaxBytesReader` body limiting (25MB limit).
3. Secure auth refresh tokens with revocation / rotation mechanism (Redis + in-memory fallback, RFC 7519 unique `jti`, and `POST /api/v1/auth/logout`).

---

## 1. Context & Technical Scope

### 1.1 Task 2.1 & 2.2: `payout-svc` Unit Test Coverage Void (Resolved)
- File `services/payout-svc/internal/service/pg_integration_test.go` had build tag `//go:build pgintegration`, leaving `internal/service` with **0.0% coverage** in normal `go test`.
- Built:
  - `services/payout-svc/internal/testutil/mock_payout_repository.go` implementing 100% of `repository.PayoutRepository` with in-memory map and `sync.RWMutex`.
  - `services/payout-svc/internal/service/payout_service_test.go` with 14 unit tests covering happy path, claim replay, resume after crash, KMS sign failure, network rejection, unknown timeout tracking, confirmation depth verification, on-chain revert, and timeout handling.
  - Achieved statement coverage of **87.3%** (>85% target satisfied).

### 1.2 Task 2.3: Webhook Body Size Limit in `broker-svc` (Resolved)
- Enforced body size protection via `http.MaxBytesReader` in `services/broker-svc/internal/http/webhook_auth.go` (`MaxWebhookBodyBytes = 25 * 1024 * 1024`).
- Oversized payloads stream-fail with 400 Bad Request ("request body exceeds maximum limit of 25MB").
- Verified with unit test `TestWebhook_PayloadLimit` streaming 25MB+1KB via memory-efficient repeating reader.

### 1.3 Task 2.4: Auth Refresh Token Revocation & Family Rotation (Resolved)
- Implemented `TokenStore` with SHA-256 token hashing, supporting Redis (`RedisTokenStore`) and thread-safe in-memory (`InMemoryTokenStore`) with resilient fallback (`FallbackTokenStore`).
- Added token rotation: upon every successful refresh, the old token is permanently revoked with 7-day TTL.
- Added RFC 7519 `jti` (JWT ID via UUID v4) to `pkg/core/security/jwt.go` ensuring all issued tokens are cryptographically distinct.
- Added `POST /api/v1/auth/logout` endpoint invalidating refresh tokens on explicit user logout.
- Fully tested across `token_store_test.go`, `refresh_service_test.go`, and `auth_handler_test.go`.

---

## 2. Architecture & Design Specification

```mermaid
flowchart TD
    subgraph PayoutTesting["Payout Service Unit Test Architecture (87.3% Coverage)"]
        MockRepo["testutil.MockPayoutRepository<br/>(In-memory, Thread-Safe)"]
        MockChain["blockchain.MockChainClient"]
        MockOutbox["mockOutboxRepo"]
        PayoutSvc["payoutService"]
        
        PayoutSvc --> MockRepo
        PayoutSvc --> MockChain
        PayoutSvc --> MockOutbox
    end

    subgraph AuthSecurity["Auth Refresh Token Security Architecture"]
        Client["Client (Refresh Request)"] --> RefreshSvc["refresh_service.go"]
        RefreshSvc --> TokenStore["Token Revocation Store<br/>(Redis + Memory Fallback)"]
        TokenStore -->|Check Revoked| Decision{Is Revoked?}
        Decision -->|Yes| Deny[Reject with 401 Unauthorized]
        Decision -->|No| Issue[Issue New Pair with JTI + Revoke Old Token]
        LogoutClient["Client (Logout Request)"] --> LogoutHandler["auth_handler.go /logout"]
        LogoutHandler --> TokenStore
    end
```

---

## 3. Detailed Task Breakdown

| # | Task | Affected Files | Verification Criteria | Status |
|---|---|---|---|---|
| **2.1** | Create thread-safe `mock_payout_repository.go` | `services/payout-svc/internal/testutil/mock_payout_repository.go` | Implements 100% of `repository.PayoutRepository`. | ✅ Done |
| **2.2** | Write comprehensive unit tests for `payout_service.go` | `services/payout-svc/internal/service/payout_service_test.go` | Coverage reached 87.3% (>85% target). | ✅ Done |
| **2.3** | Add `http.MaxBytesReader` to Webhook signature middleware | `services/broker-svc/internal/http/webhook_auth.go`, `broker_handler_test.go` | Payloads > 25MB are rejected with 400 Bad Request. | ✅ Done |
| **2.4** | Implement Refresh Token Revocation / Rotation & Logout | `services/auth-svc/internal/service/token_store.go`, `refresh_service.go`, `routes.go` | Old token revoked on refresh; re-replay blocked; logout endpoint tested. | ✅ Done |
| **2.5** | Full monorepo verification & build | `go test ./...`, `go build ./cmd/server` | 100% test pass rate across all 10 modules and successful binary build. | ✅ Done |

---

## 4. Verification & Safety Results

- `go test -cover ./services/payout-svc/internal/service/...`: **87.3% statement coverage** (All 14 tests PASS).
- `go test -v ./services/broker-svc/internal/http/...`: **All tests PASS** (including `TestWebhook_PayloadLimit`).
- `go test -v ./services/auth-svc/internal/service/...`: **All tests PASS** (including rotation, revocation, and token store).
- `go test -v ./services/auth-svc/internal/http/...`: **All tests PASS** (including `TestAuthHandler_Logout`).
- `go test ./pkg/core/... ./cmd/server/... ./services/...`: **100% PASS across 10 modules**.
- `go build -o /dev/null ./cmd/server`: **Clean compilation**.
