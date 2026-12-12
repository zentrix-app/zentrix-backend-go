# Self-Improving CI & Tech Radar Plan (`zentrix-backend-go`)

> **Goal:** Make `zentrix-backend-go` continuously self-improve over time via deterministic dependency/security automation plus a bi-weekly Tech Radar & codebase evolution pipeline, while strictly protecting `money_services` (`wallet-svc`, `payout-svc`, `migrations`) and human-in-the-loop merge rules.

## Scope & Decisions
- **Architecture:** 3-Layer Hybrid (Deterministic Self-Healing + Scheduled Tech Radar + Local `.agents/` Skill Sync).
- **Autonomy Boundary:** Automated PRs target `dev` only (never `master`, never auto-merged). Architecture/tech proposals and `money_services` changes are emitted as GitHub Issues only.
- **Note on GitHub Models:** GitHub retired `models.github.ai` on 2026-07-30, so `tech-radar` runs **100% zero-external-key by default** (Curated Official Feeds + Repo Gap Analyzer via `GITHUB_TOKEN`) and supports **optional AI synthesis** via `LLM_API_KEY` / `GEMINI_API_KEY` when configured.
- **Notifications:** GitHub Issue (`tech-radar` label) + optional Telegram summary (`TELEGRAM_BOT_TOKEN`, `TELEGRAM_CHAT_ID`).

## Tasks
1. **Plan & Memory:** Create `self-improving-ci-radar.md` and record decisions in `.agents/memory/tech-decisions.md`.
2. **Layer 1A (Renovate):** Add `.github/renovate.json` targeting `dev`, pinning GitHub Action digests, grouping Go/Docker updates, and flagging `money_services` dependencies for manual review.
3. **Layer 1B (Security & CI Hygiene):** Add `.github/workflows/security-hygiene.yml` (weekly + manual) running Trivy FS/IaC/Secret scan, `actionlint`, `golangci-lint` (advisory), and `make vulncheck`.
4. **Layer 2 (Tech Radar Engine):** Add stdlib Python scripts `scripts/tech-radar/collect_context.py` (repo snapshot + official Go/Actions/CNCF/ecosystem feeds) and `scripts/tech-radar/analyze_radar.py` (deterministic version-gap & action-hygiene analyzer + optional LLM synthesis).
5. **Layer 2 (Tech Radar Workflow):** Add `.github/workflows/tech-radar.yml` (bi-weekly + manual) to publish `[Tech Radar]` GitHub Issues and optional Telegram digests.
6. **Layer 3 (Local Agent Sync):** Add `.agents/skills/tech-radar/SKILL.md` so local IDE agents can audit Tech Radar issues and implement approved items on `feature/*` branches.
7. **Verification:** Validate JSON/YAML syntax, run `collect_context.py` & `analyze_radar.py --dry-run` locally, add unit tests for radar scripts (`scripts/tech-radar/test_tech_radar.py`), and verify `python3 -m unittest` passes.
