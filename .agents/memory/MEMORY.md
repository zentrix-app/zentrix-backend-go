# Memory Index

## User
- [user] User will manually commit; AI must not execute auto git commit or push → user-preferences.md
- [user] Communication language is Vietnamese; code, comments, and identifiers in English → user-preferences.md

## Project
- [project] Standard Go monorepo prefix is github.com/zentrix-app/zentrix-backend-go with 9 modules in go.work → project-conventions.md
- [project] Flat idiomatic Go layout with internal/entity, repository, and http handlers (no domain/ wrapper) → project-conventions.md
- [project] 100% Echo v4 HTTP transport across all 5 microservices; zero Fiber → project-conventions.md
- [project] Native SQL with pgx/v5 (pgxpool.Pool, DBTX, ResolveExecutor, WithinTransaction); zero GORM → project-conventions.md
- [project] Explicit Manual DI without Wire code generation (services/*/module, run by pkg/core/app) → project-conventions.md
- [project] Financial math uses NUMERIC(20,6) with 6-decimal floor rounding and remainder to parent → project-conventions.md
- [project] Microservices architecture: auth (:8080), wallet (:8081), broker (:8082), payout (:8083), notification (:8084) → tech-decisions.md
- [project] Transactional Outbox pattern (outbox_messages, FOR UPDATE SKIP LOCKED) with Kafka KRaft → project-conventions.md
- [project] Baseline migration 000001 is frozen once applied; schema changes go in new 000002+ files (checksummed runner) → project-conventions.md
- [project] Docker Compose infrastructure: Postgres 16 (:5433), Redis 7 (:6379), Kafka KRaft (:9094), Prometheus, Alertmanager → project-conventions.md
- [project] Kong API Gateway (:8000) with RS256 JWT validation, admin login rate limits, and HMAC webhook routing → tech-decisions.md
- [project] Dedicated branch required for major changes: feature/[slug] or fix/[slug] → project-conventions.md

## Reference
- [reference] Single Source of Truth: docs/ directory for business spec, broker contract & database schema → domain-business-rules.md
- [reference] Key constants cheat-sheet: 6-decimal floor, 1:1 USDT, 0.2 fee, 15 blocks, BEP20 → domain-business-rules.md
- [reference] Broker contract & simulator: broker-sim (:9100), dual-channel webhook HMAC + daily pull, unassigned to F0 → domain-business-rules.md
