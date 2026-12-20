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
MAX_TELEGRAM_CHARS = 3850

# Plain-Vietnamese explanations for non-tech readers across all 31 Prometheus rules.
ALERT_PLAIN_VI: dict[str, tuple[str, str]] = {
    "ServiceUnavailable": (
        "Hệ thống/API chính đang không phản hồi.",
        "Khẩn cấp — người dùng có thể không truy cập được, cần Dev kiểm tra ngay.",
    ),
    "ServiceHighErrorRate": (
        "Tỷ lệ lỗi hệ thống (5xx) đang tăng cao bất thường.",
        "Khẩn cấp — nhiều thao tác của người dùng có thể bị lỗi.",
    ),
    "ServiceHighLatencyP99": (
        "Hệ thống phản hồi chậm hơn bình thường.",
        "Theo dõi — trải nghiệm người dùng có thể bị chậm.",
    ),
    "GoroutineLeakSuspected": (
        "Tiến trình xử lý nội bộ của server tăng bất thường.",
        "Cảnh báo kỹ thuật — Dev cần kiểm tra tránh treo server.",
    ),
    "ServiceMemoryHigh": (
        "Bộ nhớ RAM của ứng dụng đang dùng ở mức cao.",
        "Cảnh báo kỹ thuật — Dev cần kiểm tra tránh sập dịch vụ.",
    ),
    "OutboxBacklogHigh": (
        "Hàng đợi gửi sự kiện/thông báo đang bị ùn ứ.",
        "Thông báo hoặc đồng bộ dữ liệu có thể bị chậm — Dev cần kiểm tra.",
    ),
    "OutboxOldestMessageStale": (
        "Có sự kiện trong hàng đợi bị kẹt lâu chưa gửi đi được.",
        "Khẩn cấp — luồng gửi sự kiện/đồng bộ có thể đang bị nghẽn, cần Dev xử lý.",
    ),
    "ReconciliationMismatchDetected": (
        "Phát hiện sai lệch dữ liệu đối soát tài chính/ví.",
        "Khẩn cấp — cần Dev & vận hành kiểm tra đối soát ngay.",
    ),
    "NegativeWalletBalanceDetected": (
        "Phát hiện ví có số dư âm bất thường.",
        "Khẩn cấp — cần Dev kiểm tra dữ liệu ví ngay.",
    ),
    "PayoutStuckPendingHigh": (
        "Nhiều yêu cầu rút tiền đang bị treo ở trạng thái chờ xử lý.",
        "Cần Dev kiểm tra luồng chi trả/blockchain.",
    ),
    "DatabasePoolNearCapacity": (
        "Kết nối vào cơ sở dữ liệu sắp đạt giới hạn.",
        "Cảnh báo kỹ thuật — cần theo dõi tải DB.",
    ),
    "DatabasePoolWaitsHigh": (
        "Các yêu cầu truy vấn cơ sở dữ liệu phải chờ lâu.",
        "Có thể làm chậm thao tác người dùng — Dev cần kiểm tra.",
    ),
    "PostgresDeadlocksDetected": (
        "Phát hiện xung đột khóa dữ liệu trong cơ sở dữ liệu.",
        "Khẩn cấp — một số giao dịch có thể bị lỗi, cần Dev kiểm tra.",
    ),
    "HostDiskSpaceLow": (
        "Ổ cứng máy chủ còn ít dung lượng trống.",
        "Cần dọn dẹp hoặc mở rộng ổ cứng sớm.",
    ),
    "HostDiskSpaceCritical": (
        "Ổ cứng máy chủ sắp đầy hoàn toàn.",
        "Khẩn cấp — hệ thống có thể ngừng ghi dữ liệu nếu không xử lý ngay.",
    ),
    "HostInodeSpaceLow": (
        "Số lượng file trên ổ cứng sắp đạt giới hạn.",
        "Cần dọn file tạm/log sớm.",
    ),
    "HostMemoryAvailableLow": (
        "Bộ nhớ RAM trống trên máy chủ còn thấp.",
        "Cần theo dõi tránh quá tải máy chủ.",
    ),
    "HostHighCPUUsage": (
        "CPU máy chủ đang chạy ở mức cao liên tục.",
        "Hệ thống có thể chậm nếu tải tiếp tục tăng.",
    ),
    "HostHighLoadAverage": (
        "Tải xử lý trung bình của máy chủ đang cao.",
        "Cần theo dõi hiệu năng máy chủ.",
    ),
    "BackupFailed": (
        "Sao lưu dữ liệu (backup) hằng ngày bị lỗi.",
        "Khẩn cấp — cần Dev kiểm tra để đảm bảo an toàn dữ liệu.",
    ),
    "BackupStale": (
        "Quá 26 giờ chưa có bản sao lưu dữ liệu mới thành công.",
        "Khẩn cấp — cần Dev kiểm tra cron backup.",
    ),
    "PostgresDown": (
        "Cơ sở dữ liệu chính (PostgreSQL) đang ngừng hoạt động.",
        "Khẩn cấp — toàn bộ hệ thống sẽ gián đoạn.",
    ),
    "RedisDown": (
        "Bộ nhớ đệm (Redis) đang ngừng hoạt động.",
        "Khẩn cấp — đăng nhập/phiên làm việc có thể bị lỗi.",
    ),
    "PostgresConnectionsHigh": (
        "Số kết nối vào PostgreSQL đang ở mức cao.",
        "Cảnh báo kỹ thuật — cần Dev theo dõi.",
    ),
    "RedisMemoryHigh": (
        "Bộ nhớ Redis sắp đầy.",
        "Cảnh báo kỹ thuật — có thể mất cache/session.",
    ),
    "EndpointProbeFailedProd": (
        "Cổng truy cập Production đang không phản hồi.",
        "Khẩn cấp — người dùng bên ngoài có thể không vào được hệ thống.",
    ),
    "EndpointProbeFailedStaging": (
        "Môi trường thử nghiệm (Staging) đang không phản hồi.",
        "Cảnh báo Staging — không ảnh hưởng khách hàng thật.",
    ),
    "StagingServerDown": (
        "Server Staging đang tắt hoặc không phản hồi.",
        "Cảnh báo Staging — không ảnh hưởng khách hàng thật.",
    ),
    "ContainerRestartingFrequently": (
        "Một dịch vụ Docker đang bị khởi động lại liên tục.",
        "Cần Dev kiểm tra log lỗi container.",
    ),
    "ContainerMemoryNearLimit": (
        "Một dịch vụ Docker đang dùng gần chạm ngưỡng RAM cho phép.",
        "Cần Dev theo dõi tránh bị kill (OOM).",
    ),
}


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


def collect_docker_status() -> tuple[list[str], list[str]]:
    """Return (running_container_names, unhealthy_descriptions)."""
    try:
        out = subprocess.check_output(
            ["docker", "ps", "--format", "{{.Names}}\t{{.Status}}"],
            text=True,
            timeout=5,
        )
    except (OSError, subprocess.SubprocessError):
        return [], []
    names: list[str] = []
    bad: list[str] = []
    for line in out.splitlines():
        if "\t" not in line:
            continue
        name, status = line.split("\t", 1)
        names.append(name)
        low = status.lower()
        if "restarting" in low or "unhealthy" in low:
            bad.append(f"{name} ({status})")
    return names, bad


def guess_container(service: str, running_names: list[str]) -> str:
    """Pick the most relevant running container name for quick dev inspection."""
    low = service.lower()
    candidates = []
    if "postgres" in low:
        candidates = ["zentrix-postgres"]
    elif "redis" in low:
        candidates = ["zentrix-redis"]
    elif "staging" in low:
        candidates = ["zentrix-server-staging"]
    else:
        candidates = ["zentrix-server-blue", "zentrix-server-green", "zentrix-server-staging"]
    for c in candidates:
        if c in running_names:
            return c
    return candidates[0]


def collect_recent_error_logs(containers: list[str], limit: int = 4) -> list[str]:
    """Extract up to `limit` recent error/fatal lines from relevant containers."""
    lines_out: list[str] = []
    for cname in containers[:2]:
        try:
            proc = subprocess.run(
                ["docker", "logs", "--tail", "80", cname],
                capture_output=True,
                text=True,
                timeout=5,
            )
            combined = (proc.stdout or "") + "\n" + (proc.stderr or "")
        except (OSError, subprocess.SubprocessError):
            continue
        for raw in reversed(combined.splitlines()):
            low = raw.lower()
            if any(k in low for k in ('"level":"error"', '"level":"fatal"', "error", "panic", "fatal")):
                clean = raw.strip()
                if len(clean) > 180:
                    clean = clean[:177] + "..."
                lines_out.append(f"[{cname}] {clean}")
                if len(lines_out) >= limit:
                    return list(reversed(lines_out))
    return list(reversed(lines_out))


def format_duration(starts_at: str) -> str:
    """Format Alertmanager RFC3339 startsAt into local time + elapsed duration."""
    if not starts_at:
        return "N/A"
    try:
        iso = starts_at.replace("Z", "+00:00")
        dt_start = dt.datetime.fromisoformat(iso)
        local_tz = dt.datetime.now().astimezone().tzinfo
        dt_local = dt_start.astimezone(local_tz)
        elapsed = dt.datetime.now(dt.timezone.utc) - dt_start.astimezone(dt.timezone.utc)
        mins = max(0, int(elapsed.total_seconds() // 60))
        hours, rem_m = divmod(mins, 60)
        days, rem_h = divmod(hours, 24)
        if days > 0:
            dur = f"{days}d {rem_h}h"
        elif hours > 0:
            dur = f"{hours}h {rem_m}m"
        else:
            dur = f"{rem_m}m"
        return f"{dt_local.strftime('%d/%m %H:%M')} (kéo dài {dur})"
    except ValueError:
        return starts_at


def fmt_pct(val: float | None) -> str:
    return f"{val:.1f}%" if val is not None else "N/A"


def build_message() -> str:
    """Build 2-tier (non-tech summary + dev copyable detail) HTML message."""
    now_str = dt.datetime.now().strftime("%Y-%m-%d %H:%M %Z").strip()
    alerts, am_ok = collect_alerts()
    total_targets, down_targets, prom_ok = collect_targets()
    running_containers, bad_containers = collect_docker_status()

    cpu_pct = prom_scalar('100 - (avg(rate(node_cpu_seconds_total{mode="idle"}[5m])) * 100)')
    ram_pct = prom_scalar("(1 - (node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes)) * 100")
    disk_pct = prom_scalar(
        '(1 - (node_filesystem_avail_bytes{mountpoint="/",fstype!="rootfs"} '
        '/ node_filesystem_size_bytes{mountpoint="/",fstype!="rootfs"})) * 100'
    )
    backup_exit = prom_scalar("zentrix_backup_last_exit_code")
    backup_age_h = prom_scalar("(time() - zentrix_backup_last_success_timestamp_seconds) / 3600")

    if backup_exit is None:
        backup_str = "Chưa có dữ liệu"
    elif int(backup_exit) != 0:
        backup_str = f"LỖI (exit {int(backup_exit)})"
    elif backup_age_h is not None:
        backup_str = f"OK ({backup_age_h:.1f}h trước)"
    else:
        backup_str = "OK"

    issues: list[str] = []
    if not am_ok:
        issues.append("Alertmanager không phản hồi (127.0.0.1:9093)")
    if not prom_ok:
        issues.append("Prometheus không phản hồi (127.0.0.1:9090)")
    if backup_exit is not None and int(backup_exit) != 0:
        issues.append(f"Sao lưu dữ liệu lỗi: {backup_str}")

    has_error = bool(alerts or down_targets or bad_containers or issues)
    up_targets = max(0, total_targets - len(down_targets))

    if not has_error:
        return "\n".join(
            [
                "🟢 <b>[ZENTRIX DAILY] Hệ thống khỏe re — mọi dịch vụ bình thường</b>",
                f"🕒 <i>{html.escape(now_str)}</i>",
                "",
                "<b>Tình trạng tổng quan:</b>",
                f"• <b>Kết nối &amp; Dịch vụ:</b> {up_targets}/{total_targets} đang hoạt động tốt",
                "• <b>Cảnh báo lỗi:</b> Không có (0)",
                f"• <b>Tài nguyên server:</b> CPU {fmt_pct(cpu_pct)} | RAM {fmt_pct(ram_pct)} | Ổ cứng {fmt_pct(disk_pct)}",
                f"• <b>Sao lưu dữ liệu:</b> {html.escape(backup_str)}",
            ]
        )

    # --- Tier 1: Non-tech / Ops Summary ---
    lines = [
        "🔴 <b>[ZENTRIX DAILY] Hệ thống đang có vấn đề cần kiểm tra</b>",
        f"🕒 <i>{html.escape(now_str)}</i>",
        "",
        "<b>1. Tóm tắt (dễ hiểu):</b>",
        f"• <b>Tổng quan:</b> {len(alerts)} cảnh báo | {len(down_targets)}/{total_targets} dịch vụ mất kết nối | {len(bad_containers)} container bất thường",
        f"• <b>Server:</b> CPU {fmt_pct(cpu_pct)} | RAM {fmt_pct(ram_pct)} | Ổ cứng {fmt_pct(disk_pct)} | Backup: {html.escape(backup_str)}",
    ]

    for iss in issues:
        lines.append(f"⚠️ {html.escape(iss)}")

    target_containers: list[str] = []
    dev_blocks: list[str] = []

    for idx, a in enumerate(alerts[:6], start=1):
        lbl = a.get("labels", {})
        ann = a.get("annotations", {})
        name = str(lbl.get("alertname", "unknown"))
        sev = str(lbl.get("severity", "unknown"))
        svc = str(lbl.get("exported_service") or lbl.get("service") or lbl.get("job") or "-")
        env = str(lbl.get("env") or "production")
        started = format_duration(str(a.get("startsAt", "")))
        plain_what, plain_impact = ALERT_PLAIN_VI.get(
            name,
            (
                str(ann.get("summary") or f"Cảnh báo kỹ thuật {name}."),
                "Cần Dev kiểm tra chi tiết bên dưới.",
            ),
        )
        icon = "🔴" if sev == "critical" else "🟡"
        lines.append(f"{icon} <b>{html.escape(plain_what)}</b>")
        lines.append(f"   ↳ <i>Tác động:</i> {html.escape(plain_impact)} (từ {html.escape(started)})")

        cname = guess_container(svc, running_containers)
        if cname not in target_containers:
            target_containers.append(cname)

        raw_desc = str(ann.get("description") or ann.get("summary") or "-")
        dev_blocks.append(
            f"[{idx}] alert={name} | severity={sev} | env={env} | service={svc}\n"
            f"    started={started}\n"
            f"    detail={raw_desc}"
        )

    if len(alerts) > 6:
        lines.append(f"<i>... và {len(alerts) - 6} cảnh báo khác.</i>")

    if down_targets:
        lines.append(f"• <b>Dịch vụ mất kết nối:</b> {', '.join(html.escape(t) for t in down_targets[:8])}")
    if bad_containers:
        lines.append("• <b>Container bất thường:</b> " + "; ".join(html.escape(c) for c in bad_containers[:5]))

    # --- Tier 2: Dev Technical Details (1-tap copy on Telegram) ---
    lines.append("")
    lines.append("<b>2. Chi tiết cho Dev (chạm để copy):</b>")

    if not target_containers:
        target_containers = ["zentrix-server-blue"]
    err_logs = collect_recent_error_logs(target_containers, limit=4)

    cmd_hint = f'ssh zentrix "docker logs --tail 60 {target_containers[0]}"'
    dev_text_parts = dev_blocks + [
        f"cmd: {cmd_hint}",
        "alerts_api: ssh zentrix \"curl -s http://127.0.0.1:9093/api/v2/alerts\"",
    ]
    if err_logs:
        dev_text_parts.append("recent_error_logs:\n" + "\n".join(err_logs))

    dev_payload = "\n".join(dev_text_parts)
    header_len = sum(len(x) + 1 for x in lines)
    budget = max(400, MAX_TELEGRAM_CHARS - header_len - 20)
    if len(dev_payload) > budget:
        dev_payload = dev_payload[: budget - 16] + "\n... (truncated)"

    lines.append(f"<pre>{html.escape(dev_payload)}</pre>")
    return "\n".join(lines)


def send_telegram(token: str, chat_id: str, thread_id: str, text: str) -> None:
    """Send HTML message to Telegram Bot API."""
    payload: dict[str, str | int] = {
        "chat_id": chat_id,
        "text": text,
        "parse_mode": "HTML",
        "disable_web_page_preview": "true",
    }
    if thread_id:
        payload["message_thread_id"] = int(thread_id)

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
        print(f"\n[length={len(text)} chars]")
        return 0

    if not token or not chat_id:
        print("TELEGRAM_BOT_TOKEN or TELEGRAM_ADMIN_CHAT_ID is missing", file=sys.stderr)
        return 1

    send_telegram(token, chat_id, thread_id, text)
    print(f"Daily Telegram summary sent successfully ({len(text)} chars).")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
