# Memory Index

## User
- [user] User will manually commit; AI must not execute auto git commit or push → user-preferences.md
- [user] Communication language is Vietnamese; code, comments, and identifiers in English → user-preferences.md

## Project
- [project] Standard Go monorepo prefix is github.com/zentrix-app/zentrix-backend-go with 10 modules in go.work (including cmd/server) → project-conventions.md
- [project] Flat idiomatic Go layout with internal/entity, repository, and http handlers (no domain/ wrapper) → project-conventions.md
- [project] 100% Echo v4 HTTP transport across all 5 modules and monoservice; zero Fiber → project-conventions.md
- [project] Native SQL with pgx/v5 (pgxpool.Pool, DBTX, ResolveExecutor, WithinTransaction); zero GORM → project-conventions.md
- [project] Explicit Manual DI without Wire code generation (services/*/module, run by pkg/core/app) → project-conventions.md
- [project] Financial math uses NUMERIC(20,6) with 6-decimal floor rounding and remainder to parent → project-conventions.md
- [project] Modular Monolith architecture: unified server (:8080) running auth, wallet, broker, payout, notification → tech-decisions.md
- [project] Transactional Outbox pattern (outbox_messages, FOR UPDATE SKIP LOCKED) with in-process event bus (zero Kafka) → project-conventions.md
- [project] Single consolidated baseline migration 000001_init.up.sql covering all 17 tables (checksummed runner) → project-conventions.md
- [project] Docker Compose full-stack: zentrix-server, zentrix-migrate, Postgres 16 (:5433), Redis 7 (:6379), Nginx Ingress (:8000), Prometheus, Alertmanager (1-command make compose-up) → project-conventions.md
- [project] Nginx Ingress (:8000) with Leaky Bucket rate limiting, real-IP resolution and Cloudflare Tunnel origin protection → tech-decisions.md
- [project] Dedicated branch required for major changes: feature/[slug] or fix/[slug] → project-conventions.md

## Reference
- [reference] Single Source of Truth: docs/ directory for business spec, broker contract & database schema → domain-business-rules.md
- [reference] Key constants cheat-sheet: 6-decimal floor, 1:1 USDT, 0.2 fee, 15 blocks, BEP20 → domain-business-rules.md
- [reference] Broker contract & simulator: broker-sim (:9100), dual-channel webhook HMAC + daily pull, unassigned to F0 → domain-business-rules.md
