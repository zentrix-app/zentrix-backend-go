#!/usr/bin/env python3
"""Collect repository snapshot and curated upstream tech signals for Tech Radar."""

from __future__ import annotations

import argparse
import json
import os
import re
import subprocess
import urllib.error
import urllib.request
import xml.etree.ElementTree as ET
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

USER_AGENT = "zentrix-tech-radar/1.0"
HTTP_TIMEOUT_SEC = 12

TRACKED_GITHUB_REPOS: list[dict[str, str]] = [
    {"repo": "actions/checkout", "category": "ci-action"},
    {"repo": "actions/setup-go", "category": "ci-action"},
    {"repo": "actions/cache", "category": "ci-action"},
    {"repo": "docker/build-push-action", "category": "ci-action"},
    {"repo": "dorny/paths-filter", "category": "ci-action"},
    {"repo": "aquasecurity/trivy-action", "category": "ci-action"},
    {"repo": "golangci/golangci-lint-action", "category": "ci-action"},
    {"repo": "rhysd/actionlint", "category": "ci-tool"},
    {"repo": "golangci/golangci-lint", "category": "go-tool"},
    {"repo": "renovatebot/renovate", "category": "ci-tool"},
    {"repo": "labstack/echo", "category": "go-lib"},
    {"repo": "jackc/pgx", "category": "go-lib"},
    {"repo": "open-telemetry/opentelemetry-go", "category": "go-lib"},
    {"repo": "prometheus/prometheus", "category": "infra"},
]

CURATED_FEEDS: list[dict[str, str]] = [
    {"name": "Go Official Blog", "url": "https://go.dev/blog/feed.atom", "category": "go"},
    {
        "name": "GitHub Changelog - Actions",
        "url": "https://github.blog/changelog/label/actions/feed/",
        "category": "ci-cd",
    },
    {
        "name": "GitHub Changelog - Security",
        "url": "https://github.blog/changelog/label/security/feed/",
        "category": "security",
    },
    {"name": "CNCF Blog", "url": "https://www.cncf.io/blog/feed/", "category": "infra"},
]


def http_get_text(url: str, headers: dict[str, str] | None = None) -> str:
    """Fetch UTF-8 response body from an HTTP(S) URL with bounded timeout."""
    req_headers = {"User-Agent": USER_AGENT}
    if headers:
        req_headers.update(headers)
    req = urllib.request.Request(url, headers=req_headers)
    with urllib.request.urlopen(req, timeout=HTTP_TIMEOUT_SEC) as resp:
        return resp.read().decode("utf-8", errors="replace")


def parse_go_work(repo_root: Path) -> dict[str, Any]:
    """Parse go.work for Go version and workspace module paths."""
    go_work = repo_root / "go.work"
    if not go_work.exists():
        return {"go_version": "", "modules": []}
    text = go_work.read_text(encoding="utf-8")
    go_ver = ""
    ver_match = re.search(r"^go\s+(\S+)", text, re.MULTILINE)
    if ver_match:
        go_ver = ver_match.group(1)
    modules = re.findall(r"^\s*\./([^\s)]+)", text, re.MULTILINE)
    return {"go_version": go_ver, "modules": modules}


def parse_go_mods(repo_root: Path, modules: list[str]) -> dict[str, Any]:
    """Extract direct dependencies from each workspace module's go.mod."""
    direct_deps: dict[str, str] = {}
    module_go_versions: dict[str, str] = {}
    for mod in modules:
        mod_file = repo_root / mod / "go.mod"
        if not mod_file.exists():
            continue
        in_require = False
        for raw_line in mod_file.read_text(encoding="utf-8").splitlines():
            line = raw_line.strip()
            if line.startswith("go "):
                module_go_versions[mod] = line.split()[1]
                continue
            if line.startswith("require ("):
                in_require = True
                continue
            if in_require and line == ")":
                in_require = False
                continue
            if line.startswith("require ") and "(" not in line:
                parts = line[len("require ") :].split()
                if len(parts) >= 2 and "// indirect" not in raw_line:
                    direct_deps.setdefault(parts[0], parts[1])
                continue
            if in_require and line and not line.startswith("//") and "// indirect" not in raw_line:
                parts = line.split()
                if len(parts) >= 2:
                    direct_deps.setdefault(parts[0], parts[1])
    return {"module_go_versions": module_go_versions, "direct_dependencies": direct_deps}


def parse_workflows(repo_root: Path) -> list[dict[str, Any]]:
    """Scan .github/workflows/*.yml for used actions and pinning hygiene."""
    wf_dir = repo_root / ".github" / "workflows"
    if not wf_dir.exists():
        return []
    results: list[dict[str, Any]] = []
    sha_re = re.compile(r"^[0-9a-f]{40}$")
    uses_re = re.compile(r"uses:\s*['\"]?([^'\"\s#]+)['\"]?")

    for wf_path in sorted(wf_dir.glob("*.y*ml")):
        actions: list[dict[str, Any]] = []
        seen: set[str] = set()
        for raw_line in wf_path.read_text(encoding="utf-8").splitlines():
            match = uses_re.search(raw_line)
            if not match:
                continue
            ref = match.group(1)
            if ref.startswith("./") or "@" not in ref:
                continue
            if ref in seen:
                continue
            seen.add(ref)
            name, version = ref.split("@", 1)
            actions.append(
                {
                    "action": name,
                    "ref": version,
                    "sha_pinned": bool(sha_re.match(version)),
                }
            )
        results.append({"file": wf_path.name, "actions": actions})
    return results


def parse_container_images(repo_root: Path) -> list[dict[str, str]]:
    """Collect base images from Dockerfile and docker-compose*.yml."""
    images: list[dict[str, str]] = []
    seen: set[tuple[str, str]] = set()
    dockerfile = repo_root / "Dockerfile"
    if dockerfile.exists():
        for match in re.finditer(r"^FROM\s+(?:--platform=\S+\s+)?(\S+)", dockerfile.read_text(encoding="utf-8"), re.MULTILINE):
            img = match.group(1)
            if img != "scratch" and ("Dockerfile", img) not in seen:
                seen.add(("Dockerfile", img))
                images.append({"source": "Dockerfile", "image": img})

    for compose_file in sorted(repo_root.glob("docker-compose*.yml")):
        for match in re.finditer(r"^\s*image:\s*['\"]?([^\s'\"]+)['\"]?", compose_file.read_text(encoding="utf-8"), re.MULTILINE):
            img = match.group(1)
            if "${" in img:
                continue
            key = (compose_file.name, img)
            if key not in seen:
                seen.add(key)
                images.append({"source": compose_file.name, "image": img})
    return images


def recent_git_commits(repo_root: Path, limit: int = 12) -> list[str]:
    """Return recent commit summaries when running inside a git checkout."""
    try:
        out = subprocess.check_output(
            ["git", "log", f"-n{limit}", "--oneline"],
            cwd=repo_root,
            stderr=subprocess.DEVNULL,
            text=True,
            timeout=5,
        )
        return [line.strip() for line in out.splitlines() if line.strip()]
    except Exception:
        return []


def collect_repo_snapshot(repo_root: Path) -> dict[str, Any]:
    """Build a compact snapshot of the repository's current stack and CI setup."""
    work = parse_go_work(repo_root)
    mods = parse_go_mods(repo_root, work["modules"])
    return {
        "go_work": work,
        "module_go_versions": mods["module_go_versions"],
        "direct_dependencies": mods["direct_dependencies"],
        "workflows": parse_workflows(repo_root),
        "container_images": parse_container_images(repo_root),
        "recent_commits": recent_git_commits(repo_root),
        "guardrails": {
            "architecture": "Modular Monolith (Echo v4, pgx/v5, Transactional Outbox, zero GORM, zero Kafka)",
            "protected_money_paths": ["services/wallet-svc", "services/payout-svc", "migrations"],
            "pr_target_branch": "dev",
        },
    }


def fetch_github_release(repo: str, token: str | None) -> dict[str, Any]:
    """Fetch latest release metadata from GitHub REST API for a repository."""
    headers = {"Accept": "application/vnd.github+json"}
    if token:
        headers["Authorization"] = f"Bearer {token}"
    url = f"https://api.github.com/repos/{repo}/releases/latest"
    try:
        payload = json.loads(http_get_text(url, headers=headers))
        body = (payload.get("body") or "").strip().splitlines()
        summary = " ".join(line.strip() for line in body[:4] if line.strip())[:240]
        return {
            "repo": repo,
            "tag": payload.get("tag_name", ""),
            "published_at": payload.get("published_at", ""),
            "url": payload.get("html_url", ""),
            "summary": summary,
            "error": "",
        }
    except urllib.error.HTTPError as exc:
        if exc.code == 404:
            return fetch_github_latest_tag(repo, headers)
        return {"repo": repo, "tag": "", "published_at": "", "url": "", "summary": "", "error": f"HTTP {exc.code}"}
    except Exception as exc:
        return {"repo": repo, "tag": "", "published_at": "", "url": "", "summary": "", "error": str(exc)}


def fetch_github_latest_tag(repo: str, headers: dict[str, str]) -> dict[str, Any]:
    """Fallback to /tags when a repo publishes tags without formal GitHub Releases."""
    url = f"https://api.github.com/repos/{repo}/tags?per_page=1"
    try:
        tags = json.loads(http_get_text(url, headers=headers))
        tag = tags[0].get("name", "") if tags else ""
        return {
            "repo": repo,
            "tag": tag,
            "published_at": "",
            "url": f"https://github.com/{repo}/tags",
            "summary": "",
            "error": "",
        }
    except Exception as exc:
        return {"repo": repo, "tag": "", "published_at": "", "url": "", "summary": "", "error": str(exc)}


def fetch_golang_versions() -> list[dict[str, Any]]:
    """Fetch latest official Go versions from go.dev JSON feed."""
    try:
        data = json.loads(http_get_text("https://go.dev/dl/?mode=json"))
        return [
            {"version": item.get("version", ""), "stable": bool(item.get("stable", True))}
            for item in data[:4]
        ]
    except Exception:
        return []


def strip_ns(tag: str) -> str:
    """Strip XML namespace prefix from an ElementTree tag."""
    return tag.rsplit("}", 1)[-1]


def parse_feed_xml(xml_text: str, limit: int = 5) -> list[dict[str, str]]:
    """Parse RSS 2.0 or Atom XML feed into normalized item dicts."""
    root = ET.fromstring(xml_text)
    entries: list[dict[str, str]] = []
    root_name = strip_ns(root.tag)

    if root_name == "rss":
        channel = next((child for child in root if strip_ns(child.tag) == "channel"), None)
        if channel is None:
            return entries
        for item in channel:
            if strip_ns(item.tag) != "item":
                continue
            data = {strip_ns(child.tag): (child.text or "").strip() for child in item}
            entries.append(
                {
                    "title": data.get("title", ""),
                    "link": data.get("link", ""),
                    "published": data.get("pubDate", ""),
                }
            )
            if len(entries) >= limit:
                break
    elif root_name == "feed":
        for entry in root:
            if strip_ns(entry.tag) != "entry":
                continue
            title = ""
            link = ""
            published = ""
            for child in entry:
                cname = strip_ns(child.tag)
                if cname == "title":
                    title = (child.text or "").strip()
                elif cname == "link" and not link:
                    link = child.attrib.get("href", "") or (child.text or "").strip()
                elif cname in ("updated", "published") and not published:
                    published = (child.text or "").strip()
            entries.append({"title": title, "link": link, "published": published})
            if len(entries) >= limit:
                break
    return entries


def fetch_feed(feed_cfg: dict[str, str]) -> dict[str, Any]:
    """Fetch and parse one RSS/Atom feed with graceful error capture."""
    try:
        xml_text = http_get_text(feed_cfg["url"])
        return {
            "name": feed_cfg["name"],
            "category": feed_cfg["category"],
            "url": feed_cfg["url"],
            "items": parse_feed_xml(xml_text, limit=5),
            "error": "",
        }
    except Exception as exc:
        return {
            "name": feed_cfg["name"],
            "category": feed_cfg["category"],
            "url": feed_cfg["url"],
            "items": [],
            "error": str(exc),
        }


def collect_upstream_signals(github_token: str | None) -> dict[str, Any]:
    """Collect upstream releases, Go versions, and curated tech feeds."""
    releases = []
    for entry in TRACKED_GITHUB_REPOS:
        rel = fetch_github_release(entry["repo"], github_token)
        rel["category"] = entry["category"]
        releases.append(rel)

    feeds = [fetch_feed(cfg) for cfg in CURATED_FEEDS]
    return {
        "go_releases": fetch_golang_versions(),
        "github_releases": releases,
        "feeds": feeds,
    }


def main() -> int:
    parser = argparse.ArgumentParser(description="Collect Tech Radar context bundle.")
    parser.add_argument("--repo-root", default=".", help="Path to repository root.")
    parser.add_argument("--out", default="/tmp/tech-radar-bundle.json", help="Output JSON path.")
    parser.add_argument("--skip-network", action="store_true", help="Skip external HTTP calls (offline test mode).")
    args = parser.parse_args()

    repo_root = Path(args.repo_root).resolve()
    github_token = os.environ.get("GITHUB_TOKEN") or None

    bundle: dict[str, Any] = {
        "generated_at": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "repo_snapshot": collect_repo_snapshot(repo_root),
        "upstream": (
            {"go_releases": [], "github_releases": [], "feeds": []}
            if args.skip_network
            else collect_upstream_signals(github_token)
        ),
    }

    out_path = Path(args.out)
    out_path.parent.mkdir(parents=True, exist_ok=True)
    out_path.write_text(json.dumps(bundle, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    print(f"Wrote Tech Radar bundle to {out_path}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
