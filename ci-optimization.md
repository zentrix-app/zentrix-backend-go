# Task: GitHub CI/CD Build Optimization

## Objective
Optimize GitHub Actions CI pipeline for `zentrix-backend-go` monorepo:
1. Multi-job parallelization (Lint/Hawk, Unit Tests, Postgres Integration Tests, Build Binaries).
2. Deep dual-layer caching (`GOMODCACHE`, `GOCACHE` `~/.cache/go-build`, and `gohawk` binary).
3. Selective CI (Path Filtering via `dorny/paths-filter@v3`) with full invalidation fallback on shared core changes.
4. Two-tier testing gate with Postgres 16 service container for money paths (`make test-pg`).
5. Unified Branch Protection Status Gate (`ci-status-gate`).

## Plan
- [x] Phase 1: Analysis & Requirements Discovery (Brainstorming Socratic Gate)
- [x] Phase 2: Create task plan `ci-optimization.md`
- [x] Phase 3: Update `.github/workflows/ci.yml` with parallel jobs, path filtering, dual caching, and postgres service container
- [x] Phase 4: Verify all 8 binaries check in CI and test migration DSN compatibility
- [x] Phase 5: Persist architectural decisions in `.agents/memory/tech-decisions.md`
- [x] Phase 6: Final Verification & Health Checks
