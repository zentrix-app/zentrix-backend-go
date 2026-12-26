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

### Bản sao lưu ngoài server (Cloudflare R2)

Khi `BACKUP_R2_BUCKET` có giá trị, `deploy.sh` mã hóa mỗi bản sao lưu bằng khóa công khai GPG rồi tải lên `production/` trong bucket. Tải lên lỗi thì gửi cảnh báo nhưng không chặn deploy; quá 26 giờ không có bản nào lên thì Prometheus báo `BackupOffsiteStale`.

**Khóa giải mã không được nằm trên server hay trong R2.** Mất khóa này là không mở được bản sao lưu nào.

1. Trên máy cá nhân, tạo cặp khóa có mật khẩu rồi cất khóa riêng vào trình quản lý mật khẩu:
   ```bash
   gpg --quick-generate-key "Zentrix DB backup" rsa4096 encr never
   gpg --armor --export "Zentrix DB backup" > backup_public.asc
   gpg --armor --export-secret-keys "Zentrix DB backup" > backup_private.asc
   ```
2. Chép `backup_public.asc` vào `/opt/zentrix-backend-go/production/.keys/`.
3. Tạo bucket, tự xóa bản cũ sau 30 ngày và cấm xóa trong 14 ngày đầu:
   ```bash
   wrangler r2 bucket create zentrix-db-backups
   wrangler r2 bucket lifecycle add zentrix-db-backups --name expire-30-days --expire-days 30
   wrangler r2 bucket lock add zentrix-db-backups --name keep-14-days --retention-days 14
   ```
4. Trong dashboard R2, tạo API token quyền **Object Read & Write** chỉ cho bucket này, rồi điền các biến `BACKUP_R2_*` (xem `.env.example`) vào `.env` production.
5. Chạy `./scripts/deploy.sh backup` và kiểm tra file `.dump.gpg` đã có trong bucket.

Khôi phục, sau khi tải file về máy có khóa riêng:

```bash
gpg --decrypt zentrix.dump.gpg > zentrix.dump
pg_restore --no-owner --exit-on-error -d <database_trống> zentrix.dump
```

Database khôi phục vẫn cần `DATA_ENCRYPTION_KEY` cũ để đọc KYC, 2FA của admin và secret SSO.

## Telegram Alerts Setup (Alertmanager & Backup)

Alertmanager (`zentrix-alertmanager`) chỉ gửi thông báo Telegram khi **cả 2 biến** `TELEGRAM_BOT_TOKEN` và `TELEGRAM_ADMIN_CHAT_ID` đều có giá trị (nếu thiếu, Alertmanager sẽ tự fallback về `dev-null`).

1. **Chuẩn bị Bot & Group Chat ID**:
   - Tạo bot qua `@BotFather` để lấy `TELEGRAM_BOT_TOKEN`.
   - Thêm bot vào group Telegram nhận cảnh báo (và đảm bảo bot có quyền gửi tin nhắn).
   - Lấy `TELEGRAM_ADMIN_CHAT_ID` của group: chat ID của group/supergroup luôn là **số âm** (thường bắt đầu bằng `-100...`, ví dụ `-1001234567890`). Có thể kiểm tra nhanh bằng cách gửi 1 tin nhắn trong group rồi gọi `https://api.telegram.org/bot<TOKEN>/getUpdates`.

2. **Điền cấu hình**:
   - **Trên GitHub CI/CD (khuyến nghị để không bị ghi đè khi deploy)**: vào Repo → `Settings → Environments → production → Secrets → ENV_FILE`, thêm:
     ```env
     TELEGRAM_BOT_TOKEN=<bot_token>
     TELEGRAM_ADMIN_CHAT_ID=-100xxxxxxxxxx
     ```
   - **Trực tiếp trên VPS Production** (`/opt/zentrix-backend-go/production/.env`): thêm 2 dòng trên rồi recreate container:
     ```bash
     cd /opt/zentrix-backend-go/production
     docker compose up -d --force-recreate alertmanager
     ```

3. **Kiểm tra Alertmanager đã nhận config Telegram**:
   ```bash
   curl -s http://127.0.0.1:9093/api/v2/status | grep -o 'telegram-ops'
   docker logs --tail 20 zentrix-alertmanager
   ```

## Daily Telegram Health Summary (08:00 mỗi ngày)

Cronjob chạy `monitoring/scripts/daily-telegram-summary.py` lúc `08:00` hằng ngày (`Asia/Ho_Chi_Minh`) để gửi báo cáo tổng hợp vào Telegram (`TELEGRAM_ADMIN_CHAT_ID` / `TELEGRAM_THREAD_ID`):
- Nếu không có lỗi: báo hệ thống khỏe re kèm chỉ số Targets UP, CPU/RAM/Disk và trạng thái Backup.
- Nếu có lỗi: báo tổng số vấn đề kèm chi tiết active alerts, target DOWN và container bất thường.

```bash
# Chạy thử không gửi tin
python3 /opt/zentrix-backend-go/production/monitoring/scripts/daily-telegram-summary.py --dry-run

# Chạy gửi ngay
python3 /opt/zentrix-backend-go/production/monitoring/scripts/daily-telegram-summary.py
```
