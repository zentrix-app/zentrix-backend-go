# Memory Index

## User
- [user] Auto commit & direct development on branch `dev` allowed until further notice from user (updated 2026-12-12) → user-preferences.md
- [user] Communication language is Vietnamese; code, comments, and identifiers in English → user-preferences.md

## Project
- [project] Standard Go monorepo prefix is github.com/zentrix-app/zentrix-backend-go with 8 modules in go.work (including cmd/server and migrations) → project-conventions.md
- [project] Flat idiomatic Go layout with internal/entity, repository, and http handlers (no domain/ wrapper) → project-conventions.md
- [project] 100% Echo v4 HTTP transport across all 4 service modules and monoservice; zero Fiber → project-conventions.md
- [project] Native SQL with pgx/v5 (pgxpool.Pool, DBTX, ResolveExecutor, WithinTransaction); zero GORM → project-conventions.md
- [project] Explicit Manual DI without Wire code generation (services/*/module, run by pkg/core/app) → project-conventions.md
- [project] Financial math uses NUMERIC(20,6) with 6-decimal floor rounding and remainder to parent → project-conventions.md
- [project] Modular Monolith architecture: unified server (:8080) running 4 modules (auth, wallet, payout, notification); broker extracted to zentrix-broker → tech-decisions.md
- [project] Transactional Outbox pattern (outbox_messages, FOR UPDATE SKIP LOCKED) with in-process event bus (zero Kafka) → project-conventions.md
- [project] Consolidated baseline 000001_init.up.sql (17 tables) + 000002_user_notifications.up.sql (18 tables total, checksummed runner) → project-conventions.md
- [project] Docker Compose full-stack: zentrix-server (blue/green), zentrix-migrate, Postgres 16 (:5433), Redis 7 (:6379), Nginx Ingress (:8000), Prometheus, Alertmanager (1-command make compose-up) → project-conventions.md
- [project] Nginx Ingress (:8000) with Leaky Bucket rate limiting, real-IP resolution and Cloudflare Tunnel origin protection → tech-decisions.md
- [project] Dedicated branch required for major changes: feature/[slug] or fix/[slug] → project-conventions.md

## Reference
- [reference] Single Source of Truth: docs/ directory for business spec, broker contract & database schema → domain-business-rules.md
- [reference] Key constants cheat-sheet: 6-decimal floor, 1:1 USDT, 0.2 fee, 15 blocks, BEP20 → domain-business-rules.md
- [reference] Broker contract: docs/business/broker-data-contract.md (external zentrix-broker repo ingests trades/clawbacks via wallet-svc Admin API) → domain-business-rules.md
