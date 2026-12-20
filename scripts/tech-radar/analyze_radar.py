#!/usr/bin/env python3
"""Analyze Tech Radar bundle and generate Markdown report + optional Telegram digest."""

from __future__ import annotations

import argparse
import json
import os
import re
import sys
import urllib.request
from pathlib import Path
from typing import Any

HTTP_TIMEOUT_SEC = 45
SEMVER_RE = re.compile(r"v?(\d+)(?:\.(\d+))?(?:\.(\d+))?")


def parse_semver_tuple(raw: str) -> tuple[int, int, int] | None:
    """Parse a tag or version string like 'v4.13.4' or 'go1.27.4' into (major, minor, patch)."""
    cleaned = raw.removeprefix("go")
    match = SEMVER_RE.search(cleaned)
    if not match:
        return None
    return (
        int(match.group(1)),
        int(match.group(2) or 0),
        int(match.group(3) or 0),
    )


def major_version(raw: str) -> int | None:
    """Return major version number when parseable."""
    parsed = parse_semver_tuple(raw)
    return parsed[0] if parsed else None


def audit_workflows(workflows: list[dict[str, Any]], releases_by_repo: dict[str, dict[str, Any]]) -> dict[str, Any]:
    """Identify unpinned GitHub Actions and newer upstream action versions."""
    unpinned: list[str] = []
    upgrades: list[dict[str, str]] = []
    seen_upgrades: set[tuple[str, str]] = set()

    for wf in workflows:
        wf_file = wf.get("file", "")
        for act in wf.get("actions", []):
            name = act.get("action", "")
            ref = act.get("ref", "")
            if not act.get("sha_pinned"):
                unpinned.append(f"`{wf_file}`: `{name}@{ref}`")

            upstream = releases_by_repo.get(name)
            if not upstream or not upstream.get("tag"):
                continue
            latest_tag = upstream["tag"]
            cur_major = major_version(ref)
            lat_major = major_version(latest_tag)
            if cur_major is not None and lat_major is not None and lat_major > cur_major:
                key = (name, latest_tag)
                if key not in seen_upgrades:
                    seen_upgrades.add(key)
                    upgrades.append(
                        {
                            "action": name,
                            "current": ref,
                            "latest": latest_tag,
                            "workflow": wf_file,
                            "url": upstream.get("url", ""),
                        }
                    )
    return {"unpinned_actions": unpinned, "action_upgrades": upgrades}


def audit_go_and_deps(snapshot: dict[str, Any], upstream: dict[str, Any], releases_by_repo: dict[str, dict[str, Any]]) -> dict[str, Any]:
    """Compare local Go runtime and core Go libs with upstream releases."""
    go_work_ver = snapshot.get("go_work", {}).get("go_version", "")
    latest_go = ""
    for item in upstream.get("go_releases", []):
        if item.get("stable"):
            latest_go = item.get("version", "").removeprefix("go")
            break

    dep_map = {
        "github.com/labstack/echo/v4": "labstack/echo",
        "github.com/jackc/pgx/v5": "jackc/pgx",
        "go.opentelemetry.io/otel": "open-telemetry/opentelemetry-go",
    }
    direct_deps = snapshot.get("direct_dependencies", {})
    dep_updates: list[dict[str, str]] = []

    for mod_path, gh_repo in dep_map.items():
        cur_ver = direct_deps.get(mod_path)
        rel = releases_by_repo.get(gh_repo)
        if not cur_ver or not rel or not rel.get("tag"):
            continue
        cur_t = parse_semver_tuple(cur_ver)
        lat_t = parse_semver_tuple(rel["tag"])
        if cur_t and lat_t and lat_t > cur_t:
            dep_updates.append(
                {
                    "module": mod_path,
                    "current": cur_ver,
                    "latest": rel["tag"],
                    "url": rel.get("url", ""),
                }
            )

    return {
        "go_work_version": go_work_ver,
        "latest_go_version": latest_go,
        "dep_updates": dep_updates,
    }


def render_deterministic_report(bundle: dict[str, Any]) -> tuple[str, dict[str, Any]]:
    """Build deterministic Markdown report and structured findings summary."""
    snapshot = bundle.get("repo_snapshot", {})
    upstream = bundle.get("upstream", {})
    releases_by_repo = {
        item["repo"]: item for item in upstream.get("github_releases", []) if item.get("repo")
    }

    wf_audit = audit_workflows(snapshot.get("workflows", []), releases_by_repo)
    go_audit = audit_go_and_deps(snapshot, upstream, releases_by_repo)

    lines: list[str] = [
        f"# 🛰️ Zentrix Tech Radar & Self-Improvement Digest",
        "",
        f"- **Generated:** `{bundle.get('generated_at', '')}`",
        f"- **Architecture Guardrails:** `{snapshot.get('guardrails', {}).get('architecture', '')}`",
        f"- **Protected Money Paths (Human Review Required):** `{', '.join(snapshot.get('guardrails', {}).get('protected_money_paths', []))}`",
        "",
        "## 1. CI/CD & GitHub Actions Audit",
    ]

    if wf_audit["action_upgrades"]:
        lines.append("### Available Major Action Upgrades")
        for upg in wf_audit["action_upgrades"]:
            link = f" ([release]({upg['url']}))" if upg["url"] else ""
            lines.append(f"- `{upg['action']}` in `{upg['workflow']}`: `{upg['current']}` → **`{upg['latest']}`**{link}")
    else:
        lines.append("- ✅ No major GitHub Action upgrades detected among tracked workflows.")

    unpinned = wf_audit["unpinned_actions"]
    lines.append("")
    lines.append(f"### Supply-Chain Pinning Check ({len(unpinned)} tag-pinned action refs)")
    if unpinned:
        lines.append("- Renovate `helpers:pinGitHubActionDigests` will propose SHA-pinned PRs to `dev` for:")
        for item in unpinned[:12]:
            lines.append(f"  - {item}")
        if len(unpinned) > 12:
            lines.append(f"  - ...and {len(unpinned) - 12} more")
    else:
        lines.append("- ✅ All tracked workflow actions are SHA-pinned.")

    lines.extend(["", "## 2. Go Runtime & Core Stack Delta"])
    cur_go = go_audit["go_work_version"] or "unknown"
    lat_go = go_audit["latest_go_version"] or "unavailable"
    lines.append(f"- **Workspace Go (`go.work`):** `{cur_go}` | **Latest stable Go:** `{lat_go}`")
    if go_audit["dep_updates"]:
        for dep in go_audit["dep_updates"]:
            link = f" ([release]({dep['url']}))" if dep["url"] else ""
            lines.append(f"- `{dep['module']}`: `{dep['current']}` → **`{dep['latest']}`**{link}")
    else:
        lines.append("- ✅ Core Go dependencies (`echo`, `pgx`, `otel`) are up to date or offline.")

    lines.extend(["", "## 3. Internet Tech Radar (Curated Official Feeds)"])
    feeds = upstream.get("feeds", [])
    has_feed_items = False
    for feed in feeds:
        items = feed.get("items", [])
        if not items:
            continue
        has_feed_items = True
        lines.append(f"### {feed.get('name', 'Feed')}")
        for item in items[:4]:
            title = item.get("title", "Untitled")
            link = item.get("link", "")
            pub = item.get("published", "")
            suffix = f" ({pub})" if pub else ""
            lines.append(f"- [{title}]({link}){suffix}" if link else f"- {title}{suffix}")
    if not has_feed_items:
        lines.append("- No external feed items collected (offline run or feeds unreachable).")

    summary_meta = {
        "action_upgrades": len(wf_audit["action_upgrades"]),
        "unpinned_actions": len(unpinned),
        "dep_updates": len(go_audit["dep_updates"]),
        "cur_go": cur_go,
        "latest_go": lat_go,
    }
    return "\n".join(lines), summary_meta


def build_llm_prompt(bundle: dict[str, Any], deterministic_md: str) -> list[dict[str, str]]:
    """Construct compact system + user messages for optional LLM architectural synthesis."""
    system = (
        "You are a Principal Go & DevOps Architect reviewing zentrix-backend-go. "
        "Respect strict invariants: Modular Monolith on Echo v4 + pgx/v5, Transactional Outbox, "
        "zero GORM, zero Kafka, and strict human review on wallet-svc/payout-svc/migrations. "
        "Propose ONLY 3 to 5 high-ROI, concrete improvements from the supplied data across "
        "(1) GitHub Actions/CI/CD, (2) Go/Backend, and (3) Infra/Observability/Security. "
        "Format in concise Vietnamese with Markdown sections. Never invent URLs or versions not in the bundle."
    )
    user = (
        "Here is the deterministic Tech Radar audit and recent upstream feeds:\n\n"
        f"{deterministic_md[:12000]}\n\n"
        "Please write section `## 4. Đề xuất Nâng cấp Ưu tiên (AI Synthesis)` containing 3-5 concrete proposals, "
        "each with: **Mục tiêu**, **Lợi ích cho Zentrix**, **Mức rủi ro (Low/Medium/High)**, and **Checklist áp dụng trên nhánh `feature/*`**."
    )
    return [{"role": "system", "content": system}, {"role": "user", "content": user}]


def call_openai_compatible(messages: list[dict[str, str]], api_key: str, base_url: str, model: str) -> str:
    """Call an OpenAI-compatible chat/completions endpoint via stdlib urllib."""
    url = base_url.rstrip("/") + "/chat/completions"
    payload = json.dumps({"model": model, "messages": messages, "temperature": 0.2}).encode("utf-8")
    req = urllib.request.Request(
        url,
        data=payload,
        headers={
            "Authorization": f"Bearer {api_key}",
            "Content-Type": "application/json",
            "User-Agent": "zentrix-tech-radar/1.0",
        },
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=HTTP_TIMEOUT_SEC) as resp:
        data = json.loads(resp.read().decode("utf-8"))
    return data["choices"][0]["message"]["content"].strip()


def call_gemini(messages: list[dict[str, str]], api_key: str, model: str) -> str:
    """Call Google Gemini generateContent REST API via stdlib urllib."""
    url = f"https://generativelanguage.googleapis.com/v1beta/models/{model}:generateContent?key={api_key}"
    combined = f"{messages[0]['content']}\n\n{messages[1]['content']}"
    payload = json.dumps({"contents": [{"parts": [{"text": combined}]}]}).encode("utf-8")
    req = urllib.request.Request(
        url,
        data=payload,
        headers={"Content-Type": "application/json"},
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=HTTP_TIMEOUT_SEC) as resp:
        data = json.loads(resp.read().decode("utf-8"))
    return data["candidates"][0]["content"]["parts"][0]["text"].strip()


def run_optional_ai_synthesis(bundle: dict[str, Any], deterministic_md: str) -> str:
    """Run optional AI synthesis when LLM_API_KEY or GEMINI_API_KEY is configured."""
    llm_key = os.environ.get("LLM_API_KEY", "").strip()
    gemini_key = os.environ.get("GEMINI_API_KEY", "").strip()
    if not llm_key and not gemini_key:
        return (
            "## 4. AI Synthesis (Optional)\n"
            "- *Chế độ Deterministic đang bật (không cần API key).* "
            "Để bật phân tích kiến trúc bằng AI, thêm `LLM_API_KEY` (+ tùy chọn `LLM_BASE_URL`, `LLM_MODEL`) "
            "hoặc `GEMINI_API_KEY` vào GitHub Secrets, hoặc mở Issue này trong IDE với skill `@tech-radar`."
        )

    messages = build_llm_prompt(bundle, deterministic_md)
    try:
        if llm_key:
            base_url = os.environ.get("LLM_BASE_URL", "https://api.openai.com/v1").strip()
            model = os.environ.get("LLM_MODEL", "gpt-4o-mini").strip()
            return call_openai_compatible(messages, llm_key, base_url, model)
        model = os.environ.get("GEMINI_MODEL", "gemini-2.5-flash").strip()
        return call_gemini(messages, gemini_key, model)
    except Exception as exc:
        print(f"Warning: AI synthesis failed, using deterministic fallback: {exc}", file=sys.stderr)
        return (
            "## 4. AI Synthesis (Fallback)\n"
            f"- ⚠️ AI synthesis unavailable (`{exc}`). Review sections 1–3 above or analyze locally with `@tech-radar`."
        )


def build_telegram_digest(meta: dict[str, Any], issue_url: str = "") -> str:
    """Create a concise plain-Markdown summary suitable for Telegram messages."""
    parts = [
        "🛰️ *Zentrix Tech Radar*",
        f"• Go: `{meta['cur_go']}` (latest: `{meta['latest_go']}`)",
        f"• Action upgrades available: *{meta['action_upgrades']}*",
        f"• Unpinned action refs: *{meta['unpinned_actions']}*",
        f"• Core Go lib updates: *{meta['dep_updates']}*",
    ]
    if issue_url:
        parts.append(f"• Details: {issue_url}")
    return "\n".join(parts)


def main() -> int:
    parser = argparse.ArgumentParser(description="Analyze Tech Radar bundle and emit Markdown report.")
    parser.add_argument("--bundle", default="/tmp/tech-radar-bundle.json", help="Input JSON bundle path.")
    parser.add_argument("--out", default="/tmp/tech-radar-report.md", help="Output Markdown report path.")
    parser.add_argument("--telegram-out", default="", help="Optional output path for Telegram digest.")
    parser.add_argument("--webhook-out", default="", help="Optional output path for Discord/Webhook digest.")
    parser.add_argument("--deterministic-only", action="store_true", help="Skip optional LLM synthesis.")
    args = parser.parse_args()

    bundle = json.loads(Path(args.bundle).read_text(encoding="utf-8"))
    deterministic_md, meta = render_deterministic_report(bundle)

    if args.deterministic_only:
        ai_section = (
            "## 4. AI Synthesis (Skipped)\n"
            "- Chạy với `--deterministic-only`. Có thể dùng skill `@tech-radar` trong IDE để phân tích sâu miễn phí."
        )
    else:
        ai_section = run_optional_ai_synthesis(bundle, deterministic_md)

    final_md = f"{deterministic_md}\n\n{ai_section}\n"
    out_path = Path(args.out)
    out_path.parent.mkdir(parents=True, exist_ok=True)
    out_path.write_text(final_md, encoding="utf-8")

    digest_out = args.webhook_out or args.telegram_out
    if digest_out:
        digest_path = Path(digest_out)
        digest_path.parent.mkdir(parents=True, exist_ok=True)
        digest_path.write_text(build_telegram_digest(meta) + "\n", encoding="utf-8")

    print(f"Wrote Tech Radar report to {out_path}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
