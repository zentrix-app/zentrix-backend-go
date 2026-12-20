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

# Standard Vietnamese descriptions for non-tech / management readers (31 rules).
ALERT_PLAIN_VI: dict[str, tuple[str, str]] = {
    "ServiceUnavailable": (
        "Dịch vụ API chính đang ngừng phản hồi.",
        "Gián đoạn truy cập người dùng — cần kỹ thuật xử lý khẩn cấp.",
    ),
    "ServiceHighErrorRate": (
        "Tỷ lệ lỗi hệ thống (HTTP 5xx) tăng cao bất thường.",
        "Nhiều yêu cầu của người dùng có thể thất bại — cần kiểm tra ngay.",
    ),
    "ServiceHighLatencyP99": (
        "Thời gian phản hồi của hệ thống chậm hơn ngưỡng cho phép.",
        "Trải nghiệm người dùng bị chậm — cần theo dõi và tối ưu.",
    ),
    "GoroutineLeakSuspected": (
        "Số lượng tiến trình xử lý nội bộ tăng bất thường.",
        "Nguy cơ quá tải bộ nhớ — cần kỹ thuật kiểm tra.",
    ),
    "ServiceMemoryHigh": (
        "Mức sử dụng RAM của dịch vụ ứng dụng vượt ngưỡng an toàn.",
        "Nguy cơ gián đoạn dịch vụ nếu tiếp tục tăng.",
    ),
    "OutboxBacklogHigh": (
        "Hàng đợi truyền sự kiện/thông báo đang bị tồn đọng.",
        "Thông báo hoặc đồng bộ dữ liệu có thể bị trễ — cần kỹ thuật kiểm tra.",
    ),
    "OutboxOldestMessageStale": (
        "Có sự kiện trong hàng đợi bị kẹt quá lâu chưa được xử lý.",
        "Luồng gửi sự kiện/đồng bộ đang bị nghẽn — cần xử lý khẩn cấp.",
    ),
    "ReconciliationMismatchDetected": (
        "Phát hiện sai lệch trong đối soát dữ liệu ví/giao dịch.",
        "Ảnh hưởng trực tiếp đến số dư — cần đối soát và xử lý khẩn cấp.",
    ),
    "NegativeWalletBalanceDetected": (
        "Phát hiện tài khoản ví có số dư âm bất thường.",
        "Bất thường dữ liệu tài chính — cần kiểm tra khẩn cấp.",
    ),
    "PayoutStuckPendingHigh": (
        "Số lượng yêu cầu chi trả chờ xử lý tăng cao bất thường.",
        "Giao dịch rút tiền có thể bị chậm — cần kiểm tra luồng chi trả.",
    ),
    "DatabasePoolNearCapacity": (
        "Số kết nối tới cơ sở dữ liệu sắp đạt ngưỡng tối đa.",
        "Nguy cơ nghẽn truy vấn — cần theo dõi tải hệ thống.",
    ),
    "DatabasePoolWaitsHigh": (
        "Các truy vấn cơ sở dữ liệu phải chờ cấp phát kết nối lâu.",
        "Tốc độ xử lý hệ thống bị suy giảm — cần kỹ thuật kiểm tra.",
    ),
    "PostgresDeadlocksDetected": (
        "Phát hiện xung đột khóa dữ liệu (deadlock) trong PostgreSQL.",
        "Một số giao dịch có thể bị lỗi — cần kỹ thuật kiểm tra.",
    ),
    "HostDiskSpaceLow": (
        "Dung lượng trống ổ cứng máy chủ xuống dưới ngưỡng an toàn.",
        "Cần dọn dẹp dữ liệu hoặc mở rộng lưu trữ sớm.",
    ),
    "HostDiskSpaceCritical": (
        "Dung lượng ổ cứng máy chủ sắp hết.",
        "Hệ thống có thể ngừng ghi dữ liệu — cần xử lý khẩn cấp.",
    ),
    "HostInodeSpaceLow": (
        "Số lượng tệp tin (inode) trên ổ cứng sắp đạt giới hạn.",
        "Cần dọn dẹp tệp tạm và log sớm.",
    ),
    "HostMemoryAvailableLow": (
        "Bộ nhớ RAM khả dụng của máy chủ còn thấp.",
        "Cần theo dõi để tránh quá tải máy chủ.",
    ),
    "HostHighCPUUsage": (
        "Mức sử dụng CPU máy chủ duy trì ở ngưỡng cao.",
        "Hiệu năng xử lý có thể bị suy giảm.",
    ),
    "HostHighLoadAverage": (
        "Chỉ số tải trung bình (Load Average) của máy chủ tăng cao.",
        "Cần theo dõi tình trạng tài nguyên máy chủ.",
    ),
    "BackupFailed": (
        "Tác vụ sao lưu dữ liệu hằng ngày thất bại.",
        "Rủi ro an toàn dữ liệu — cần kỹ thuật kiểm tra ngay.",
    ),
    "BackupStale": (
        "Quá 26 giờ chưa ghi nhận bản sao lưu dữ liệu thành công mới.",
        "Rủi ro an toàn dữ liệu — cần kiểm tra lịch sao lưu.",
    ),
    "PostgresDown": (
        "Hệ quản trị cơ sở dữ liệu PostgreSQL ngừng hoạt động.",
        "Toàn bộ hệ thống bị gián đoạn — cần xử lý khẩn cấp.",
    ),
    "RedisDown": (
        "Hệ thống bộ nhớ đệm Redis ngừng hoạt động.",
        "Phiên đăng nhập và tác vụ thời gian thực bị ảnh hưởng.",
    ),
    "PostgresConnectionsHigh": (
        "Số lượng kết nối đồng thời tới PostgreSQL ở mức cao.",
        "Cần theo dõi tải truy vấn cơ sở dữ liệu.",
    ),
    "RedisMemoryHigh": (
        "Bộ nhớ sử dụng của Redis sắp đạt giới hạn.",
        "Có thể gây mất dữ liệu đệm hoặc gián đoạn phiên.",
    ),
    "EndpointProbeFailedProd": (
        "Cổng truy cập Production không phản hồi kiểm tra sức khỏe.",
        "Người dùng bên ngoài có thể không truy cập được hệ thống.",
    ),
    "EndpointProbeFailedStaging": (
        "Cổng truy cập môi trường Staging không phản hồi.",
        "Chỉ ảnh hưởng môi trường thử nghiệm, không tác động người dùng thật.",
    ),
    "StagingServerDown": (
        "Máy chủ môi trường Staging đang ngừng hoạt động.",
        "Chỉ ảnh hưởng môi trường thử nghiệm, không tác động người dùng thật.",
    ),
    "ContainerRestartingFrequently": (
        "Một dịch vụ Docker bị khởi động lại liên tục.",
        "Dịch vụ không ổn định — cần kỹ thuật kiểm tra log lỗi.",
    ),
    "ContainerMemoryNearLimit": (
        "Một dịch vụ Docker sử dụng RAM gần chạm ngưỡng giới hạn.",
        "Nguy cơ bị hệ thống tự động ngắt (OOM) — cần theo dõi.",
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


def format_log_line(raw: str) -> tuple[str, str]:
    """Convert raw Zap JSON log into concise `HH:MM:SS msg — error (caller)` + dedup key."""
    try:
        obj = json.loads(raw)
    except json.JSONDecodeError:
        clean = raw.strip()
        if len(clean) > 140:
            clean = clean[:137] + "..."
        return clean, clean

    ts_raw = str(obj.get("timestamp", ""))
    hhmmss = "--:--:--"
    if ts_raw:
        try:
            dt_obj = dt.datetime.fromisoformat(ts_raw.replace("Z", "+00:00"))
            dt_local = dt_obj.astimezone(dt.datetime.now().astimezone().tzinfo)
            hhmmss = dt_local.strftime("%H:%M:%S")
        except ValueError:
            pass

    msg = str(obj.get("msg") or obj.get("message") or "").strip()
    err = str(obj.get("error") or "").strip()
    caller = str(obj.get("caller") or "").strip()
    if "/" in caller:
        caller = caller.rsplit("/", 1)[-1]

    core = f"{msg} — {err}" if err else msg
    if len(core) > 110:
        core = core[:107] + "..."
    suffix = f" ({caller})" if caller else ""
    return f"{hhmmss} {core}{suffix}".strip(), f"{msg}|{err}|{caller}"


def collect_recent_error_logs(containers: list[str], limit: int = 3) -> list[str]:
    """Extract up to `limit` unique recent error/fatal lines from relevant containers."""
    lines_out: list[str] = []
    seen_keys: set[str] = set()
    for cname in containers[:2]:
        try:
            proc = subprocess.run(
                ["docker", "logs", "--tail", "100", cname],
                capture_output=True,
                text=True,
                timeout=5,
            )
            combined = (proc.stdout or "") + "\n" + (proc.stderr or "")
        except (OSError, subprocess.SubprocessError):
            continue
        for raw in reversed(combined.splitlines()):
            low = raw.lower()
            if not any(k in low for k in ('"level":"error"', '"level":"fatal"', "panic", "fatal")):
                continue
            formatted, dedup_key = format_log_line(raw)
            if dedup_key in seen_keys:
                continue
            seen_keys.add(dedup_key)
            lines_out.append(f"• {formatted}")
            if len(lines_out) >= limit:
                return lines_out
    return lines_out


def format_duration(starts_at: str) -> tuple[str, str]:
    """Return (local_time_str, elapsed_str) from Alertmanager RFC3339 startsAt."""
    if not starts_at:
        return "N/A", "N/A"
    try:
        dt_start = dt.datetime.fromisoformat(starts_at.replace("Z", "+00:00"))
        dt_local = dt_start.astimezone(dt.datetime.now().astimezone().tzinfo)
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
        return dt_local.strftime("%d/%m %H:%M"), dur
    except ValueError:
        return starts_at, "N/A"


def fmt_pct(val: float | None) -> str:
    return f"{val:.1f}%" if val is not None else "N/A"


def build_message() -> str:
    """Build standard SRE 2-tier Telegram report (Ops/Management + Dev Debug)."""
    now_str = dt.datetime.now().strftime("%d/%m/%Y %H:%M")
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
        backup_str = "Chưa ghi nhận"
    elif int(backup_exit) != 0:
        backup_str = f"Thất bại (mã {int(backup_exit)})"
    elif backup_age_h is not None:
        backup_str = f"Ổn định ({backup_age_h:.1f}h trước)"
    else:
        backup_str = "Ổn định"

    issues: list[str] = []
    if not am_ok:
        issues.append("Alertmanager không phản hồi (127.0.0.1:9093)")
    if not prom_ok:
        issues.append("Prometheus không phản hồi (127.0.0.1:9090)")
    if backup_exit is not None and int(backup_exit) != 0:
        issues.append(f"Tác vụ sao lưu dữ liệu: {backup_str}")

    has_error = bool(alerts or down_targets or bad_containers or issues)
    up_targets = max(0, total_targets - len(down_targets))

    if not has_error:
        return "\n".join(
            [
                f"🟢 <b>ZENTRIX DAILY REPORT · {html.escape(now_str)}</b>",
                "Trạng thái: <b>Hệ thống hoạt động bình thường</b>",
                "",
                f"• <b>Dịch vụ:</b> {up_targets}/{total_targets} trực tuyến",
                "• <b>Cảnh báo:</b> 0 đang mở",
                f"• <b>Tài nguyên:</b> CPU {fmt_pct(cpu_pct)} · RAM {fmt_pct(ram_pct)} · Ổ cứng {fmt_pct(disk_pct)}",
                f"• <b>Sao lưu:</b> {html.escape(backup_str)}",
            ]
        )

    crit_count = sum(1 for a in alerts if a.get("labels", {}).get("severity") == "critical")
    warn_count = len(alerts) - crit_count
    header_badge = "🔴" if (crit_count > 0 or down_targets or bad_containers or issues) else "🟡"

    summary_bits: list[str] = []
    if crit_count:
        summary_bits.append(f"{crit_count} khẩn cấp")
    if warn_count:
        summary_bits.append(f"{warn_count} cảnh báo")
    if down_targets:
        summary_bits.append(f"{len(down_targets)} dịch vụ mất kết nối")
    if bad_containers:
        summary_bits.append(f"{len(bad_containers)} container bất thường")
    if not summary_bits:
        summary_bits.append(f"{len(issues)} lỗi giám sát")

    lines = [
        f"{header_badge} <b>ZENTRIX DAILY REPORT · {html.escape(now_str)}</b>",
        f"Trạng thái: <b>{html.escape(' · '.join(summary_bits))}</b>",
        "",
        "<b>Tổng quan sự cố</b>",
    ]

    for iss in issues:
        lines.append(f"⚠️ {html.escape(iss)}")

    target_containers: list[str] = []
    dev_blocks: list[str] = []

    for a in alerts[:6]:
        lbl = a.get("labels", {})
        ann = a.get("annotations", {})
        name = str(lbl.get("alertname", "unknown"))
        sev = str(lbl.get("severity", "unknown"))
        svc = str(lbl.get("exported_service") or lbl.get("service") or lbl.get("job") or "-")
        env = str(lbl.get("env") or "production")
        started_str, dur_str = format_duration(str(a.get("startsAt", "")))

        plain_what, plain_impact = ALERT_PLAIN_VI.get(
            name,
            (
                str(ann.get("summary") or f"Phát sinh cảnh báo {name}."),
                "Cần kỹ thuật kiểm tra chi tiết bên dưới.",
            ),
        )
        icon = "🔴" if sev == "critical" else "🟡"
        lines.append(f"{icon} <b>{html.escape(plain_what)}</b> ({html.escape(svc)})")
        lines.append(f"   Tác động: {html.escape(plain_impact)} · Kéo dài {html.escape(dur_str)}")

        cname = guess_container(svc, running_containers)
        if cname not in target_containers:
            target_containers.append(cname)

        raw_desc = str(ann.get("description") or ann.get("summary") or "-")
        dev_blocks.append(
            f"{name} ({sev} · {env} · {svc})\n"
            f"Started: {started_str} ({dur_str})\n"
            f"{raw_desc}"
        )

    if len(alerts) > 6:
        lines.append(f"<i>... và {len(alerts) - 6} cảnh báo khác.</i>")

    if down_targets:
        lines.append(f"• <b>Mất kết nối:</b> {', '.join(html.escape(t) for t in down_targets[:8])}")
    if bad_containers:
        lines.append("• <b>Container:</b> " + "; ".join(html.escape(c) for c in bad_containers[:5]))

    lines.append("")
    lines.append(
        f"<b>Hạ tầng:</b> {up_targets}/{total_targets} dịch vụ · "
        f"CPU {fmt_pct(cpu_pct)} · RAM {fmt_pct(ram_pct)} · Ổ cứng {fmt_pct(disk_pct)} · "
        f"Sao lưu: {html.escape(backup_str)}"
    )

    # --- Tier 2: Dev Debug Block (clean, 1-tap copy) ---
    lines.append("")
    lines.append("<b>Chi tiết kỹ thuật (Dev)</b>")

    if not target_containers:
        target_containers = ["zentrix-server-blue"]
    err_logs = collect_recent_error_logs(target_containers, limit=3)

    dev_parts = ["\n\n".join(dev_blocks)] if dev_blocks else []
    if err_logs:
        dev_parts.append(f"Recent errors ({target_containers[0]}):\n" + "\n".join(err_logs))
    dev_parts.append(f'Check: ssh zentrix "docker logs --tail 60 {target_containers[0]}"')

    dev_payload = "\n\n".join(p for p in dev_parts if p)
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
