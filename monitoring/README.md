# Zentrix Monitoring & Logging Runbook

Stack chạy trên VPS `zentrix`:
- **Core stack** (`/opt/zentrix-backend-go/production/docker-compose.yml`): `zentrix-prometheus` (`127.0.0.1:9090`), `zentrix-alertmanager` (`127.0.0.1:9093`), `zentrix-postgres-exporter`, `zentrix-redis-exporter`.
- **Observability stack** (`/opt/zentrix-backend-go/production/monitoring/docker-compose.observability.yml`): `zentrix-node-exporter`, `zentrix-cadvisor`, `zentrix-blackbox-exporter`, `zentrix-loki` (retention `14d`), `zentrix-alloy` (logs + staging metrics), `zentrix-grafana`.

## Truy cập Grafana (không expose public)

1. **Qua Tailscale**: `http://100.74.26.81:3000`
2. **Qua SSH tunnel**:
   ```bash
   ssh -L 3000:127.0.0.1:3000 zentrix
   # Mở http://127.0.0.1:3000
   ```
- Tài khoản: `admin` / mật khẩu lưu trong `/opt/zentrix-backend-go/production/monitoring/.env.observability` (`chmod 600`).

## Truy cập Prometheus / Alertmanager

```bash
ssh -L 9090:127.0.0.1:9090 -L 9093:127.0.0.1:9093 zentrix
```

## Reload & Vận hành

```bash
# Reload Prometheus config & alert rules (không cần restart container)
curl -X POST http://127.0.0.1:9090/-/reload

# Khởi động / cập nhật observability stack
cd /opt/zentrix-backend-go/production/monitoring
docker compose -f docker-compose.observability.yml up -d

# Host hardening (cần sudo, idempotent)
sudo bash /opt/zentrix-backend-go/production/monitoring/scripts/host-hardening.sh
```

## Backup Alert & Metrics

- Cron `0 2 * * *` chạy `deploy.sh backup`.
- Khi backup fail: gửi Telegram trực tiếp **và** ghi `zentrix_backup_last_exit_code=1` vào `monitoring/textfile_collector/zentrix_backup.prom` (Prometheus alert `BackupFailed` / `BackupStale` > 26h).
