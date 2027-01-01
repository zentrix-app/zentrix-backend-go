# Zentrix Monitoring & Logging Runbook

Stack chạy trên VPS `zentrix`:
- **Core stack** (`/opt/zentrix-backend-go/production/docker-compose.yml` + `docker-compose.production.yml`, ghép qua `COMPOSE_FILE` trong `.env`): `zentrix-prometheus` (`127.0.0.1:9090`), `zentrix-alertmanager` (`127.0.0.1:9093`), `zentrix-postgres-exporter`, `zentrix-redis-exporter`.
- **Observability stack** (`/opt/zentrix-backend-go/production/monitoring/docker-compose.observability.yml`): `zentrix-node-exporter`, `zentrix-cadvisor`, `zentrix-blackbox-exporter`, `zentrix-loki` (retention `14d`), `zentrix-alloy` (logs + staging metrics), `zentrix-grafana`.

## Truy cập Grafana (không expose public)

1. **Qua Tailscale**: `http://100.74.26.81:3000`
2. **Qua SSH tunnel**:
   ```bash
   ssh -L 3000:127.0.0.1:3000 zentrix
   # Mở http://127.0.0.1:3000
   ```
- Tài khoản: `admin` / mật khẩu lưu trong `/opt/zentrix-backend-go/production/monitoring/.env.observability` (`chmod 600`):

  ```env
  GRAFANA_ADMIN_PASSWORD=<bắt buộc, không có giá trị mặc định>
  # Tùy chọn: địa chỉ để mở Grafana qua Tailscale, mặc định 127.0.0.1
  # GRAFANA_BIND_ADDR=<ip_tailscale>
  ```

- Grafana chỉ đọc mật khẩu này khi tạo volume lần đầu. Để đổi mật khẩu của Grafana đang chạy (gồm cả trường hợp deploy cảnh báo vẫn còn mật khẩu `changeme`), sửa file trên rồi chạy:

  ```bash
  cd /opt/zentrix-backend-go/production
  sed -n 's/^GRAFANA_ADMIN_PASSWORD=//p' monitoring/.env.observability \
    | docker exec -i zentrix-grafana grafana cli admin reset-admin-password --password-from-stdin
  ```

## Truy cập Prometheus / Alertmanager

```bash
ssh -L 9090:127.0.0.1:9090 -L 9093:127.0.0.1:9093 zentrix
```

## Reload & Vận hành

```bash
# Reload Prometheus config & alert rules (không cần restart container)
curl -X POST http://127.0.0.1:9090/-/reload

# Khởi động / cập nhật observability stack (deploy production cũng tự chạy bước này)
cd /opt/zentrix-backend-go/production
./scripts/deploy.sh observability

# Host hardening (cần sudo, idempotent)
sudo bash /opt/zentrix-backend-go/production/monitoring/scripts/host-hardening.sh
```

Deploy production copy config của Grafana, Loki, Alloy và blackbox từ repo, nên sửa trực tiếp trên VPS sẽ bị ghi đè. Lỗi ở phần này chỉ tạo cảnh báo, không làm hỏng bản deploy. File đã xóa khỏi repo phải được xóa tay trên VPS.

## Tra log theo request

Mỗi response có header `X-Request-ID`. ID này đi theo log HTTP, service, SQL chậm hoặc lỗi, outbox, webhook đối tác và payout, kể cả khi gửi lại webhook hoặc poller xác nhận giao dịch sau đó. Lệnh rút tự động có ID dạng `auto-<uuid>`. Lệnh rút cần duyệt mang ID của request duyệt. Trong Grafana, mở **Explore → Loki**:

```logql
{env="production"} | request_id="<id>"   # log của server
{service="ingress"} |= "rid=<id>"        # access log của Nginx, gồm cả 429 và 502
```

Tìm ID từ một lệnh rút: `SELECT request_id FROM payout_transactions WHERE withdrawal_id = '<id>'`.

## Lỗi do Nginx tự trả

`zentrix_ingress_responses_total{status, answered_by, env}` đếm từ access log. `answered_by="nginx"` là request không có phản hồi từ app: 429 (bị giới hạn tốc độ), 502 và 504 (không gọi được app). Các request này không có trong metric của app. Alert: `IngressCannotReachApp`, `IngressRateLimitHigh`.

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

## Dead-man's switch

Alert `Watchdog` luôn bật. Alertmanager gửi nó tới `ALERT_DEADMAN_URL` mỗi 5 phút; khi VPS, Prometheus hoặc Alertmanager chết, dịch vụ bên ngoài không nhận được tín hiệu và sẽ cảnh báo.

1. Tạo một check trên Healthchecks.io (hoặc dịch vụ tương đương): period `5 phút`, grace `10 phút`, gửi thông báo qua kênh không nằm trên VPS này.
2. Thêm `ALERT_DEADMAN_URL=<ping_url>` vào secret `ENV_FILE` của môi trường production. Bỏ trống thì tính năng tắt.

`ALERT_WEBHOOK_URL` chỉ dùng cho backup, báo cáo hằng ngày và cảnh báo quản trị. Alertmanager cần Discord hoặc Telegram.

## Kiểm tra config và alert

```bash
make monitoring-check   # Cần Docker; CI cũng chạy lệnh này
```

Test của alert nằm ở `monitoring/prometheus/tests/alerts_test.yml`.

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
