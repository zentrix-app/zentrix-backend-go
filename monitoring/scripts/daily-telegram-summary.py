#!/usr/bin/env python3
"""Daily Telegram health summary for Zentrix production monitoring."""

from __future__ import annotations

import datetime as dt
import html
import json
import os
import subprocess
import sys
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

PROM_URL = os.environ.get("PROMETHEUS_URL", "http://127.0.0.1:9090").rstrip("/")
AM_URL = os.environ.get("ALERTMANAGER_URL", "http://127.0.0.1:9093").rstrip("/")
HTTP_TIMEOUT = 8


def load_env_file(path: Path) -> dict[str, str]:
    """Parse KEY=VALUE pairs from a .env file without shell evaluation."""
    env: dict[str, str] = {}
    if not path.is_file():
        return env
    for raw in path.read_text(encoding="utf-8").splitlines():
        line = raw.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        k, _, v = line.partition("=")
        k = k.strip()
        v = v.strip().strip('"').strip("'")
        if k:
            env[k] = v
    return env


def fetch_json(url: str) -> dict | list | None:
    """Fetch JSON from a local HTTP endpoint, returning None on failure."""
    try:
        req = urllib.request.Request(url, headers={"Accept": "application/json"})
        with urllib.request.urlopen(req, timeout=HTTP_TIMEOUT) as resp:
            return json.loads(resp.read().decode("utf-8"))
    except (urllib.error.URLError, TimeoutError, json.JSONDecodeError, OSError):
        return None


def prom_scalar(expr: str) -> float | None:
    """Query Prometheus instant vector and return the first float value."""
    qs = urllib.parse.urlencode({"query": expr})
    data = fetch_json(f"{PROM_URL}/api/v1/query?{qs}")
    if not isinstance(data, dict) or data.get("status") != "success":
        return None
    results = data.get("data", {}).get("result", [])
    if not results:
        return None
    try:
        return float(results[0]["value"][1])
    except (KeyError, IndexError, ValueError, TypeError):
        return None


def collect_alerts() -> tuple[list[dict], bool]:
    """Return active alerts from Alertmanager and whether Alertmanager responded."""
    data = fetch_json(f"{AM_URL}/api/v2/alerts")
    if not isinstance(data, list):
        return [], False
    active = [a for a in data if a.get("status", {}).get("state") == "active"]
    return active, True


def collect_targets() -> tuple[int, list[str], bool]:
    """Return (total_targets, down_target_names, prom_ok)."""
    data = fetch_json(f"{PROM_URL}/api/v1/targets")
    if not isinstance(data, dict) or data.get("status") != "success":
        return 0, [], False
    targets = data.get("data", {}).get("activeTargets", [])
    down: list[str] = []
    for t in targets:
        if t.get("health") != "up":
            labels = t.get("labels", {})
            name = labels.get("service") or labels.get("job") or t.get("scrapeUrl", "unknown")
            down.append(str(name))
    return len(targets), down, True


def collect_unhealthy_containers() -> list[str]:
    """Check docker ps for containers that are restarting or unhealthy."""
    try:
        out = subprocess.check_output(
            ["docker", "ps", "--format", "{{.Names}}\t{{.Status}}"],
            text=True,
            timeout=5,
        )
    except (OSError, subprocess.SubprocessError):
        return []
    bad: list[str] = []
    for line in out.splitlines():
        if "\t" not in line:
            continue
        name, status = line.split("\t", 1)
        low = status.lower()
        if "restarting" in low or "unhealthy" in low:
            bad.append(f"{name} ({status})")
    return bad


def fmt_pct(val: float | None) -> str:
    return f"{val:.1f}%" if val is not None else "N/A"


def build_message() -> str:
    """Build compact HTML summary message for Telegram."""
    now_str = dt.datetime.now().strftime("%Y-%m-%d %H:%M %Z").strip()
    alerts, am_ok = collect_alerts()
    total_targets, down_targets, prom_ok = collect_targets()
    bad_containers = collect_unhealthy_containers()

    cpu_pct = prom_scalar('100 - (avg(rate(node_cpu_seconds_total{mode="idle"}[5m])) * 100)')
    ram_pct = prom_scalar("(1 - (node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes)) * 100")
    disk_pct = prom_scalar(
        '(1 - (node_filesystem_avail_bytes{mountpoint="/",fstype!="rootfs"} '
        '/ node_filesystem_size_bytes{mountpoint="/",fstype!="rootfs"})) * 100'
    )
    backup_exit = prom_scalar("zentrix_backup_last_exit_code")
    backup_age_h = prom_scalar("(time() - zentrix_backup_last_success_timestamp_seconds) / 3600")

    if backup_exit is None:
        backup_str = "N/A"
    elif int(backup_exit) != 0:
        backup_str = f"FAILED (code {int(backup_exit)})"
    elif backup_age_h is not None:
        backup_str = f"OK ({backup_age_h:.1f}h ago)"
    else:
        backup_str = "OK"

    issues: list[str] = []
    if not am_ok:
        issues.append("Alertmanager không phản hồi (127.0.0.1:9093)")
    if not prom_ok:
        issues.append("Prometheus không phản hồi (127.0.0.1:9090)")
    if backup_exit is not None and int(backup_exit) != 0:
        issues.append(f"Backup lỗi: {backup_str}")

    has_error = bool(alerts or down_targets or bad_containers or issues)
    up_targets = max(0, total_targets - len(down_targets))

    if not has_error:
        return "\n".join(
            [
                "🟢 <b>[DAILY] Zentrix System Health</b>",
                f"<code>{html.escape(now_str)} +07</code> · All Systems Operational",
                "",
                "<blockquote>"
                f"<b>Targets:</b>  {up_targets}/{total_targets} UP\n"
                "<b>Alerts:</b>   0 active\n"
                f"<b>Host:</b>     CPU {fmt_pct(cpu_pct)} · RAM {fmt_pct(ram_pct)} · Disk {fmt_pct(disk_pct)}\n"
                f"<b>Backup:</b>   {html.escape(backup_str)}"
                "</blockquote>",
            ]
        )

    lines = [
        "🔴 <b>[DAILY] Zentrix Incident Summary</b>",
        f"<code>{html.escape(now_str)} +07</code> · {len(alerts)} active · {len(down_targets)}/{total_targets} DOWN",
        "",
        "<blockquote>"
        f"<b>Host:</b> CPU {fmt_pct(cpu_pct)} · RAM {fmt_pct(ram_pct)} · Disk {fmt_pct(disk_pct)} · Backup: {html.escape(backup_str)}"
        "</blockquote>",
    ]

    for iss in issues:
        lines.append(f"⚠️ {html.escape(iss)}")

    if alerts:
        lines.append("\n<b>Active Alerts:</b>")
        for a in alerts[:10]:
            lbl = a.get("labels", {})
            ann = a.get("annotations", {})
            name = html.escape(str(lbl.get("alertname", "unknown")))
            sev = html.escape(str(lbl.get("severity", "unknown")))
            svc = html.escape(str(lbl.get("exported_service") or lbl.get("service") or lbl.get("job") or "-"))
            summary = html.escape(str(ann.get("summary") or ann.get("description") or ""))
            icon = "🔴" if sev == "critical" else "🟡"
            lines.append(f"{icon} <b>{name}</b> (<code>{sev} · {svc}</code>)\n   {summary}")
        if len(alerts) > 10:
            lines.append(f"<i>... và {len(alerts) - 10} alert khác.</i>")

    if down_targets:
        lines.append("\n<b>Targets DOWN:</b> " + ", ".join(html.escape(t) for t in down_targets[:10]))

    if bad_containers:
        lines.append("\n<b>Containers bất thường:</b>")
        for c in bad_containers[:10]:
            lines.append(f"• {html.escape(c)}")

    return "\n".join(lines)


def send_telegram(token: str, chat_id: str, thread_id: str, text: str) -> None:
    """Send HTML message to Telegram Bot API."""
    payload: dict[str, str | int] = {
        "chat_id": chat_id,
        "text": text,
        "parse_mode": "HTML",
        "disable_web_page_preview": "true",
    }
    tid = thread_id.strip()
    if tid:
        if not tid.isdigit():
            raise ValueError(f"Invalid TELEGRAM_THREAD_ID: {tid!r}")
        payload["message_thread_id"] = int(tid)

    body = urllib.parse.urlencode(payload).encode("utf-8")
    req = urllib.request.Request(
        f"https://api.telegram.org/bot{token}/sendMessage",
        data=body,
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=15) as resp:
        res = json.loads(resp.read().decode("utf-8"))
        if not res.get("ok"):
            raise RuntimeError(f"Telegram API error: {res}")


def main() -> int:
    default_env = Path(__file__).resolve().parents[2] / ".env"
    env_file = Path(os.environ.get("ENV_FILE", str(default_env)))
    file_env = load_env_file(env_file)

    token = os.environ.get("TELEGRAM_BOT_TOKEN") or file_env.get("TELEGRAM_BOT_TOKEN", "")
    chat_id = os.environ.get("TELEGRAM_ADMIN_CHAT_ID") or file_env.get("TELEGRAM_ADMIN_CHAT_ID", "")
    thread_id = os.environ.get("TELEGRAM_THREAD_ID") or file_env.get("TELEGRAM_THREAD_ID", "")

    text = build_message()
    if "--dry-run" in sys.argv:
        print(text)
        return 0

    if not token or not chat_id:
        print("TELEGRAM_BOT_TOKEN or TELEGRAM_ADMIN_CHAT_ID is missing", file=sys.stderr)
        return 1

    send_telegram(token, chat_id, thread_id, text)
    print("Daily Telegram summary sent successfully.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
