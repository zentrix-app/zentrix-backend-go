# API đọc cho Admin (`/api/v1/admin/*`)

> Bổ sung ngày 21/12/2026. Module `services/admin-svc`, chạy trong monoservice.
> Dữ liệu là dữ liệu thật do sàn gửi (webhook, sao kê) và các module khác đã ghi. Xem [`../business/broker-data-contract.md`](../business/broker-data-contract.md) và [`../database/schema.md`](../database/schema.md).

## 1. Nguyên tắc

- **Chỉ đọc.** Module chỉ chạy `SELECT`, không ghi gì. Mọi thao tác ghi (duyệt rút, gán F0, upload sao kê…) vẫn đi qua endpoint của module sở hữu.
- **Chỉ admin.** Mọi route cần `Authorization: Bearer <admin access token>`. Thiếu token → `401`. Token người dùng thường → `403`.
- **Xem toàn bộ tenant.** Không truyền `tenant_id` thì trả dữ liệu mọi sàn.
- Tiền và lot trả về dạng **chuỗi thập phân** (`"37.8"`).
- Clawback được cộng vào cột `clawback_usd` dưới dạng **số dương**. `rebate_usd` của từng dòng clawback trong `/trades` vẫn là số âm, như khi lưu.
- `commission_usd` là **số ròng**: đã trừ các dòng hoàn hoa hồng do clawback.
- "Ngày" trong biểu đồ tính theo giờ `Asia/Ho_Chi_Minh`.

## 2. Tham số chung

| Tham số | Kiểu | Ghi chú |
| :--- | :--- | :--- |
| `tenant_id` | UUID | Lọc theo sàn |
| `from`, `to` | RFC3339 hoặc `YYYY-MM-DD` | `YYYY-MM-DD` là 00:00 giờ VN. `to` không tính chính nó |
| `status`, `type`, `role`, `symbol` | chuỗi | Không phân biệt hoa thường |
| `search` | chuỗi | Tìm gần đúng, không phân biệt hoa thường |
| `page`, `page_size` | số | Mặc định `1` và `50`, tối đa `500` |

Sai định dạng → `400` kèm tên tham số. Route có phân trang trả thêm khối `pagination` chuẩn.

## 3. Endpoint

| Endpoint | Trả về | Lọc |
| :--- | :--- | :--- |
| `GET /admin/tenants?days=30` | Mọi sàn: số F0/F1/F2, số tài khoản MT (và số chưa có chủ), số khách partner, F0, lần nhận trade gần nhất, sao kê gần nhất, tổng `days` ngày gần nhất (lệnh, lot, rebate, clawback, hoa hồng), số lệnh rút `NEEDS_REVIEW` và đang chạy, SSO đã cấu hình chưa | `days` (1–366) |
| `GET /admin/tenants/:id?days=30` | Một sàn, cùng cấu trúc. Không có → `404` | `days` |
| `GET /admin/members` | Thành viên kèm tài khoản MT, cấp trên, số lệnh, lot, rebate, hoa hồng nhận, số dư ví | `tenant_id`, `role`, `status`, `search` (tên, email, mã giới thiệu, số tài khoản), phân trang |
| `GET /admin/trading-accounts/unowned` | Tài khoản MT sàn đã báo nhưng chưa ai liên kết, kèm số lệnh và rebate (F0 đang giữ 100%) | `tenant_id`, `search`, phân trang |
| `GET /admin/trades` | Lệnh `TRADE`/`CLAWBACK` mới nhất trước, kèm người hưởng và tổng hoa hồng đã chia | `tenant_id`, `type`, `status`, `symbol`, `from`/`to` (theo `close_time`), `search` (ticket, tài khoản, email, tên), phân trang |
| `GET /admin/withdrawals` | Lệnh rút của mọi người, kèm thành viên và trạng thái on-chain từ `payout_transactions` (`payout`, có thể `null`) | `tenant_id`, `status`, `from`/`to` (theo `requested_at`), `search` (tên, email, ví, tx hash, id), phân trang |
| `GET /admin/withdrawals/summary` | Số lệnh và tổng tiền theo từng trạng thái | `tenant_id` |
| `GET /admin/statements` | Sao kê ngày sàn gửi (PULL/UPLOAD), số dòng nhận/từ chối, lỗi | `tenant_id`, `status`, `from`/`to` (theo ngày sao kê), phân trang |
| `GET /admin/analytics` | Tổng trong kỳ (lệnh, lot, rebate, clawback, hoa hồng, tài khoản hoạt động, thành viên mới, rút tiền), số liệu từng ngày (đủ mọi ngày, ngày trống = 0), top 10 theo sàn, symbol và tài khoản | `tenant_id`, `from`/`to` (mặc định 30 ngày, tối đa 366) |
| `GET /admin/agents` | F1 xếp hạng theo hoa hồng trong kỳ: số F2, số người có giao dịch, lệnh, lot, rebate, clawback của cả nhánh, hoa hồng kỳ này và kỳ trước cùng độ dài | `tenant_id`, `from`/`to` |
| `GET /admin/activity?minutes=30` | Số lệnh nhận mỗi phút trong `minutes` phút gần nhất (theo `received_at`), dùng cho widget "đang hoạt động" | `minutes` (1–240) |

## 4. Kiểm thử

- Unit: `cd services/admin-svc && go test ./...`
- Postgres thật: `make test-pg PG_TEST_DSN=...` (biến `ADMIN_PG_TEST_DSN`). Test dựng một sàn có F0 > F1 > F2, lệnh, clawback, hoa hồng, sao kê và lệnh rút, rồi so từng con số.
