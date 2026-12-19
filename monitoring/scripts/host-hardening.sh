#!/usr/bin/env bash
# ==============================================================================
# Zentrix VPS Host Hardening & Log Hygiene (requires sudo/root)
# Run on VPS: sudo bash /opt/zentrix-backend-go/production/monitoring/scripts/host-hardening.sh
# Safe & idempotent: can be re-run without breaking running containers.
# ==============================================================================
set -euo pipefail

if [[ "${EUID}" -ne 0 ]]; then
  echo "[ERROR] Please run as root (sudo bash $0)" >&2
  exit 1
fi

echo "[1/4] Configuring systemd-journald limits (max 300M, retention 14d)..."
mkdir -p /etc/systemd/journald.conf.d
cat <<'EOF' > /etc/systemd/journald.conf.d/limits.conf
[Journal]
SystemMaxUse=300M
SystemKeepFree=2G
MaxRetentionSec=14day
RuntimeMaxUse=100M
EOF
systemctl restart systemd-journald
journalctl --vacuum-size=300M

echo "[2/4] Configuring Docker daemon default json-file log rotation..."
if [[ ! -f /etc/docker/daemon.json ]]; then
  mkdir -p /etc/docker
  cat <<'EOF' > /etc/docker/daemon.json
{
  "log-driver": "json-file",
  "log-opts": {
    "max-size": "20m",
    "max-file": "3"
  }
}
EOF
  echo "  Created /etc/docker/daemon.json (applies to newly created containers)."
  systemctl reload docker || echo "  [WARN] Could not reload docker; config applies after next docker restart."
else
  echo "  /etc/docker/daemon.json already exists; merging log-driver/log-opts if absent..."
  python3 - <<'PY'
import json
path = "/etc/docker/daemon.json"
with open(path, "r") as f:
    data = json.load(f)
changed = False
if "log-driver" not in data:
    data["log-driver"] = "json-file"
    changed = True
opts = data.setdefault("log-opts", {})
if "max-size" not in opts:
    opts["max-size"] = "20m"
    changed = True
if "max-file" not in opts:
    opts["max-file"] = "3"
    changed = True
if changed:
    with open(path, "w") as f:
        json.dump(data, f, indent=2)
        f.write("\n")
    print("  Updated /etc/docker/daemon.json")
else:
    print("  No changes needed in /etc/docker/daemon.json")
PY
fi

echo "[3/4] Configuring logrotate for PostgreSQL cron backup log..."
cat <<'EOF' > /etc/logrotate.d/zentrix-backup
/opt/zentrix-backend-go/production/backups/cron-backup.log {
    weekly
    rotate 4
    compress
    delaycompress
    missingok
    notifempty
    copytruncate
}
EOF
logrotate -d /etc/logrotate.d/zentrix-backup >/dev/null 2>&1 && echo "  logrotate config OK"

echo "[4/4] Installing and enabling fail2ban for sshd..."
if ! command -v fail2ban-client >/dev/null 2>&1; then
  DEBIAN_FRONTEND=noninteractive apt-get update -qq
  DEBIAN_FRONTEND=noninteractive apt-get install -y -qq fail2ban
fi
cat <<'EOF' > /etc/fail2ban/jail.d/sshd-local.conf
[sshd]
enabled = true
port = ssh
backend = systemd
maxretry = 5
findtime = 10m
bantime = 1h
EOF
systemctl enable --now fail2ban
systemctl restart fail2ban
fail2ban-client status sshd || true

echo ""
echo "=== Summary ==="
du -sh /var/log/journal 2>/dev/null || true
if command -v ufw >/dev/null 2>&1; then
  ufw status verbose || true
fi
echo ""
echo "[REMINDER] Remember to rotate TELEGRAM_BOT_TOKEN via BotFather and update"
echo "           /opt/zentrix-backend-go/production/.env, then recreate alertmanager:"
echo "           cd /opt/zentrix-backend-go/production && docker compose up -d --force-recreate alertmanager"
echo "[DONE] Host hardening completed."
