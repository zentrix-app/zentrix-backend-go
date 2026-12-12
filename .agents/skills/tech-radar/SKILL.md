---
name: tech-radar
description: Review bi-weekly Tech Radar issues or run local tech/CI evolution analysis for zentrix-backend-go and implement approved upgrades safely.
when_to_use: "When the user wants to review Tech Radar proposals, check newer GitHub Actions / Go / DevOps tech for the repo, or apply an approved improvement."
allowed-tools: Read, Bash, Grep, Glob, Edit, Write
version: 1.0.0
---

# Tech Radar & Continuous Evolution Protocol

> **Goal:** Keep `zentrix-backend-go` modern and secure without breaking `money_services` (`wallet-svc`, `payout-svc`, `migrations`) or introducing unvetted hype.

## Workflow

1. **Gather Current Snapshot & Upstream Signals**
   - Run locally (free, zero API keys needed):
     ```bash
     python3 scripts/tech-radar/collect_context.py --repo-root . --out /tmp/tech-radar-bundle.json
     python3 scripts/tech-radar/analyze_radar.py --bundle /tmp/tech-radar-bundle.json --out /tmp/tech-radar-report.md --deterministic-only
     ```
   - Or read the latest open GitHub Issue labeled `tech-radar` (`gh issue list --label tech-radar --state open`).

2. **Evaluate Against Zentrix Guardrails**
   - **Preserve core stack:** Modular Monolith, Echo v4, `pgx/v5`, Transactional Outbox, zero GORM, zero Kafka.
   - **Protect money paths:** Any change touching `services/wallet-svc`, `services/payout-svc`, `migrations/`, `NUMERIC(20,6)`, or row locks requires explicit user approval and `make test-pg` verification.
   - **Filter criteria:** Propose only mature, actively maintained tech/actions with clear ROI (CI speed, CVE reduction, latency, or maintainability).

3. **Implement Approved Changes Safely**
   - Work on a dedicated branch (`feature/tech-radar-<slug>` or `chore/<slug>`), never commit/push automatically unless user handles git manually.
   - Verify after changes: `make lint && make hawk && make test` (plus `actionlint` if `.github/workflows/` changed).
