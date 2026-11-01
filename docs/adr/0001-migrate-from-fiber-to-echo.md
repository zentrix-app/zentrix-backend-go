# ADR-0001: Migrate HTTP Transport Layer from Fiber v2 to Echo v4

## Status
Accepted

## Context
Zentrix backend is an affiliate and broker rebate platform built with a microservice architecture (`auth-svc`, `broker-svc`, `notification-svc`, `payout-svc`, `wallet-svc`) using PostgreSQL (`pgx`), Kafka, and Docker.

Initially, Fiber v2 was used across all services. While Fiber offers a convenient Express-like DX and fast routing, it is built on top of `fasthttp` rather than the Go standard library `net/http`. This introduces several architectural and operational concerns:

1. **Non-standard Ecosystem & Adapter Overhead:** 
   Observability and profiling tools (Prometheus `promhttp`, OpenTelemetry, pprof) require bridge adapters (`fasthttpadaptor`), complicating integration and introducing edge-case overhead.
2. **Buffer Pooling & Memory Re-use Risks:**
   `fasthttp` recycles request contexts and buffers via `sync.Pool`. Passing request-derived context or values into background goroutines or async workers risks silent memory corruption or data races unless deep-copied.
3. **Context Interoperability:**
   Standard Go `context.Context` must be bridged via `c.UserContext()`, whereas idiomatic Go libraries expect standard `http.Request` context propagation.

## Options Considered

| Option | Pros | Cons | Complexity | Evaluation |
|---|---|---|---|---|
| **Fiber v2 (`fasthttp`)** | Fast routing, familiar Express.js DX, rich built-in middleware | Not `net/http` compliant; buffer reuse data race hazards; adaptor overhead for OTel/Prometheus | Low (current state) | Unsuitable for enterprise tracing and standard Go goroutine patterns |
| **Go 1.22+ `net/http`** | Zero dependencies, 100% standard, method/wildcard routing in stdlib | Excessive boilerplate for JSON binding, validation, error mapping, and middleware chaining | Medium-High | Too much repetitive boilerplate for 5 microservices |
| **Chi (`go-chi/chi/v5`)** | Idiomatic, lightweight, 100% `net/http` compatible | Lacks built-in JSON binder and response helpers (requires writing custom utility suite) | Medium | Good alternative, but requires more boilerplate helpers |
| **Echo v4 (`labstack/echo/v4`)** | 100% `net/http` compliant; clean DX matching Fiber (`c.Bind`, `c.JSON`); native `context.Context`; safe goroutines | Migration effort across transport files | Low-Medium | **Chosen**: Best balance of standard compliance and developer ergonomics |

## Decision
Migrate the HTTP transport layer across the Zentrix monorepo from **Fiber v2** to **Echo v4**.

- Keep Clean Architecture boundary: Business domain (`service/`), data access (`repository/`), and message queues (`worker/`) remain completely decoupled from any HTTP framework.
- Replace Fiber dependencies strictly within `internal/http`, `internal/middleware`, `cmd/`, and `pkg/core`.

## Consequences
### Positive
- **100% `net/http` Compatibility:** Native integration with Prometheus (`echo.WrapHandler`), OpenTelemetry, and standard Go middleware.
- **Elimination of `fasthttp` memory hazards:** `c.Request().Context()` is standard, safe to propagate across goroutines without risk of sync.Pool buffer overwrites.
- **Smooth Developer Experience:** Echo provides equivalent ergonomics to Fiber (`c.Bind`, `c.JSON`, `c.Param`, `c.QueryParam`), minimizing cognitive friction.
- **Removal of dependencies:** Removed `github.com/valyala/fasthttp` and `fasthttpadaptor` from core dependencies.

### Negative / Risks
- Refactoring blast radius: ~42 files across `pkg/core` and 5 microservices.
- Test suites: Tests using Fiber's `app.Test` must be updated to standard `httptest.NewRecorder` and `e.ServeHTTP`.

### Mitigation
- Execute migration iteratively in 5 phases using Go Workspaces (`go.work`):
  1. `pkg/core` (response, middleware, telemetry)
  2. `notification-svc` & `payout-svc`
  3. `auth-svc` & `broker-svc`
  4. `wallet-svc`
  5. Full workspace verification & cleanup (`go test ./...`)

## Revisit Trigger
Reconsider only if a unified gRPC/Connect transport layer is adopted across all microservices, replacing REST/JSON entirely.
