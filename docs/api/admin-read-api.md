# API đọc cho Admin (`/api/v1/admin/*`)

> Bổ sung ngày 21/12/2026. Module `services/admin-svc`, chạy trong monoservice.
> Dữ liệu là dữ liệu thật do sàn gửi (webhook, sao kê) và các module khác đã ghi. Xem [`../business/broker-data-contract.md`](../business/broker-data-contract.md) và [`../database/schema.md`](../database/schema.md).

## 1. Nguyên tắc

- **Các endpoint trong tài liệu này chỉ đọc.** Module còn ghi gói dịch vụ, thuê bao, hóa đơn, cờ và nhật ký, xem [mục 7 của `admin-operations-api.md`](./admin-operations-api.md). Thao tác ghi khác (duyệt rút, upload sao kê…) vẫn đi qua endpoint của module sở hữu.
- **Chỉ admin.** Mọi route cần `Authorization: Bearer <admin access token>`. Thiếu token → `401`. Token người dùng thường → `403`.
- **Theo phạm vi sàn của admin**, đọc từ database ở mỗi request. `SUPER_ADMIN` và admin có `all_tenants` xem mọi sàn; admin khác chỉ thấy các sàn được giao. Sàn ngoài phạm vi: `403` khi chỉ đích danh (`:id` hoặc `tenant_id`), bị loại khỏi danh sách, tổng, số trang và mọi mảng con khi không chỉ định. Admin bị khóa → `401`.
- Tiền và lot trả về dạng **chuỗi thập phân** (`"37.8"`).
- Clawback được cộng vào cột `clawback_usd` dưới dạng **số dương**. `rebate_usd` của từng dòng clawback trong `/trades` vẫn là số âm, như khi lưu.
- `commission_usd` là **số ròng**: đã trừ các dòng hoàn hoa hồng do clawback. Mọi khoảng thời gian của hoa hồng tính theo `close_time` của lệnh gốc (giống `/trades` và `/analytics`), không theo lúc ghi sổ, để số liệu giữa các endpoint khớp nhau.
- **(02/01)** `rebate_usd` ở mọi endpoint là số **sàn trả**, trước phí Zentrix; `commission_usd` và `shares` là số thành viên thật sự nhận, sau phí. `platform_fee_usd` chỉ có trong response của `SUPER_ADMIN`, vai trò khác không nhận trường này.
- `rebate_usd` của `/tenants` và `/agents` là rebate **gộp** của lệnh `TRADE`, clawback tách riêng ở `clawback_usd`. `rebate_usd` của `/members` và `/trading-accounts/unowned` là số **ròng** (đã cộng các dòng clawback âm).
- Tên thành viên là `tenant_users.display_name`, do SSO của chính sàn đó cung cấp; chưa có thì trả mã khách bên sàn (`external_user_uuid`). Không bao giờ trả hay tìm theo `users.name` vì tên đó có thể đến từ sàn khác.
- "Ngày" trong biểu đồ tính theo giờ `Asia/Ho_Chi_Minh`.

## 2. Tham số chung

| Tham số | Kiểu | Ghi chú |
| :--- | :--- | :--- |
| `tenant_id` | UUID | Lọc theo sàn. Dùng được cho mọi danh sách, `/analytics` và `/activity` |
| `from`, `to` | RFC3339 hoặc `YYYY-MM-DD` | `YYYY-MM-DD` là 00:00 giờ VN. `to` không tính chính nó |
| `status`, `type`, `role`, `symbol` | chuỗi | Không phân biệt hoa thường |
| `search` | chuỗi | Tìm gần đúng, không phân biệt hoa thường; `%` và `_` được hiểu đúng nghĩa đen |
| `page`, `page_size` | số | Mặc định `1` và `50`, tối đa `500` (giá trị ngoài khoảng bị kẹp lại) |
| `latest` | `true`/`false` | Chỉ `/statements`: chỉ giữ bản nhận mới nhất của mỗi sàn mỗi ngày (bản kéo lại/tải lên thay bản cũ) |

Sai định dạng (kể cả số không hợp lệ ở `page`, `page_size`, `days`, `minutes`) → `400` kèm tên tham số. Route có phân trang trả thêm khối `pagination` chuẩn.

## 3. Endpoint

| Endpoint | Trả về | Lọc |
| :--- | :--- | :--- |
| `GET /admin/tenants?days=30` | Mọi sàn: số F0/F1/F2 và số F2 chưa liên kết, số tài khoản MT (và số chưa có chủ), số khách partner, F0 lâu nhất (kèm `client_id` và ngày bắt đầu; tổng số F0 ở `members.f0`, tên mọi F0 ở `f0_names`), lần nhận trade gần nhất, sao kê gần nhất, tổng `days` ngày gần nhất (lệnh, lot, rebate, clawback, hoa hồng, `commission_recalled_usd` là phần hoa hồng đã bị thu hồi) và hoa hồng từ đầu tháng, số lệnh rút `NEEDS_REVIEW` (`withdrawals_in_review`) và số lệnh chờ duyệt `PENDING_APPROVAL` (`withdrawals_pending_approval`), số và tổng tiền lệnh rút đang chạy, SSO đã cấu hình chưa | `days` (1–400) |
| `GET /admin/tenants/:id?days=30` | Một sàn, cùng cấu trúc. Không có → `404` | `days` |
| `GET /admin/tenants/:id/broker-tree` | Tuyến đại lý theo dữ liệu sàn: `last_reported_at` (`null` = sàn chưa gửi `tier`), `clients_total` (khách sàn báo có cấp), `in_tree` (đã áp dụng vào cây), `not_signed_in` (đã trong cây nhưng chưa đăng nhập Zentrix), `problems` (tối đa 100, mới nhất trước: `client_id`, `name`, `tier`, `parent_client_id`, `problem`, `reported_at`). `problem`: `parent_unknown` (chưa báo người tuyến trên), `parent_not_f1`, `parent_not_f0`, `has_agents` (F0 bị đổi vai trò khi còn F1); hệ thống tự thử lại. Quyền như chi tiết sàn | — |
| `GET /admin/members` | Thành viên kèm `client_id` (mã khách bên sàn), `signed_in` (`false` = sàn đã xếp vào cây nhưng chưa đăng nhập Zentrix, email khi đó chỉ là địa chỉ giữ chỗ `@unclaimed.invalid`), tài khoản MT, cấp trên, số lệnh, lot (tổng và trong tháng), rebate, hoa hồng nhận, số dư ví, `wallet_status` (`ACTIVE`/`FROZEN`, `null` nếu chưa có ví) và `frozen_reason` | `tenant_id`, `role`, `status`, `search` (tên, email, mã khách bên sàn, số tài khoản), phân trang |
| `GET /admin/trading-accounts/unowned` | Tài khoản MT sàn đã báo nhưng chưa ai liên kết, kèm số lệnh, rebate (đang chờ xếp nhánh), lần giao dịch cuối và lot trong tháng | `tenant_id`, `search`, phân trang |
| `GET /admin/trades` | Lệnh `TRADE`/`CLAWBACK` mới nhất trước, kèm người giao dịch, tổng hoa hồng đã chia, `platform_fee_usd` (phí Zentrix, âm ở dòng thu hồi, chỉ `SUPER_ADMIN`), `f1_name` (đại lý của nhánh lúc chia, `null` nếu không có) và `shares`: từng người được chia (`role`, `name`, `r1`, `r2`, `amount_usd`, `recalled_usd` là số đã bị thu hồi, `held` = còn chờ đối soát). `shares` rỗng khi lệnh đang chờ sàn xếp nhánh (`status` = `PENDING`) | `tenant_id`, `type`, `status`, `symbol`, `from`/`to` (theo `close_time`), `search` (ticket, tài khoản, email, tên), phân trang |
| `GET /admin/withdrawals` | Lệnh rút của mọi người, kèm thành viên và trạng thái on-chain từ `payout_transactions` (`payout`, có thể `null`; `chain_id` là chain đã ký, `send_error` là lý do node không nhận giao dịch: `NO_GAS`, `REJECTED`, `UNKNOWN`), `source` (`MANUAL`/`AUTO`), `approved_by`, `approved_at` | `tenant_id`, `status`, `from`/`to` (theo `requested_at`), `search` (tên, email, ví, tx hash, id), phân trang |
| `GET /admin/withdrawals/summary` | Số lệnh và tổng tiền theo từng trạng thái | `tenant_id` |
| `GET /admin/statements` | Sao kê ngày sàn gửi (PULL/UPLOAD), số dòng nhận/từ chối, lỗi | `tenant_id`, `status`, `from`/`to` (theo ngày sao kê), `latest`, phân trang |
| `GET /admin/analytics` | Dữ liệu cho trang tổng quan dạng **fact đã gom nhóm** (mục 4), để client tự lọc và cộng chính xác | `from`/`to` (mặc định 366 ngày gần nhất, tối đa 400) |
| `GET /admin/agents` | F1 xếp hạng theo hoa hồng trong kỳ: số F2, số người có giao dịch, lệnh, lot, rebate, clawback của cả nhánh, hoa hồng kỳ này và kỳ trước cùng độ dài, R1/R2 đang hiệu lực (`null` nếu chưa đặt), hoa hồng từng ngày (`trend`), top 3 trader theo hoa hồng F1 nhận từ họ | `tenant_id`, `from`/`to` (mặc định 30 ngày) |
| `GET /admin/activity?minutes=30` | Số lệnh nhận mỗi phút trong `minutes` phút gần nhất (theo `received_at`), dùng cho widget "đang hoạt động" | `minutes` (1–240) |

### Phí Zentrix theo lot (02/01)

Chỉ `SUPER_ADMIN`; `OPERATOR` và `TENANT` nhận `403`. Đặt mức phí và ghi lần chuyển tiền là API của wallet-svc. Quy tắc ở [mục 4.7 của đặc tả](../business/user-spec.md).

| Endpoint | Trả về | Lọc |
| :--- | :--- | :--- |
| `GET /admin/platform-fees` | `rates`: mức đang dùng trước (`*` là mặc định), rồi các mức đã hết hiệu lực, mới nhất trước; `created_by` là email admin. `symbols`: symbol có giao dịch 30 ngày gần nhất, nhiều lot trước, kèm `rebate_usd` sàn trả và `usd_per_lot` đang áp dụng (`null` = chưa đặt). `lots` là lot chuẩn: 1 lot cent = 0.01 | `tenant_id` (bắt buộc) |
| `GET /admin/platform-wallet` | `balance_usd` = `earned_usd` − `transferred_usd`, có thể âm. `earned_usd` là phí đã giải ngân trừ phần hoàn khi thu hồi, `held_usd` là phí của lệnh chưa giải ngân (không nằm trong số dư), `transferred_usd` không tính lần chuyển đã hủy. `tenants`: từng sàn có phí | — |
| `GET /admin/platform-wallet/ledger` | Sổ cái, mới nhất trước: `type` (`FEE`, `CLAWBACK`, `TRANSFER`, `TRANSFER_VOID`), `amount_usd` có dấu, `balance_after`, và `settlement_id`, `ticket` hoặc `tx_hash` tùy loại | `tenant_id` (không gồm lần chuyển), `type`, `page`, `limit` |
| `GET /admin/platform-wallet/transfers` | Các lần chuyển sang ví riêng của Zentrix, gồm cả lần đã hủy; `recorded_by` là email admin | `page`, `limit` |

`GET /admin/settlements` có thêm `platform_fee_usd` cho `SUPER_ADMIN`: tổng phí của các lệnh và khoản thu hồi trong kỳ, đã vào ví hay chưa. `expected_usd` = `platform_fee_usd` + tổng `shares`. Nhật ký của thao tác về phí không gắn với sàn nào, nên chỉ `SUPER_ADMIN` thấy trong `GET /admin/audit-logs`.

## 4. Fact của `/admin/analytics`

Ngày (`d`) là ngày theo giờ VN. `t` là mã sàn, `r` là cấp, `a` là id F1 đứng đầu nhánh (`""` nếu là F0, F2 treo dưới F0, hoặc chưa có chủ), `s` là symbol, `k` là loại tài khoản MT.

| Mảng | Gom theo | Giá trị | Ghi chú |
| :--- | :--- | :--- | :--- |
| `commission` | `d, t, r, a, s, k` | `commission`, `clawback` | `r` là **người nhận** hoa hồng. Ngày theo `close_time` của lệnh. Clawback là số dương |
| `trades` | `d, t, r, a, s, k` | `lots`, `trades` | `r` là **người giao dịch**, `NONE` nếu tài khoản chưa có chủ |
| `new_members` | `d, t, r, a` | `n` | Theo ngày tạo `tenant_users` |
| `member_totals` | `t, r, a` | `n`, `linked` | Số hiện tại. `linked` không tính F2 chưa có cấp trên |
| `withdrawals` | `d, t, r, a, large` | `n`, `amount`, `confirmed`, `fast` | Không tính lệnh `FAILED`. `large` = trên `large_withdrawal_usdt`. `fast` = xác nhận trong 5 phút |
| `statements` | `t, date` | `status` | Bản nhận sau cùng của mỗi ngày |

Kèm danh sách `tenants` (mã, tên) và `agents` (F1: id, sàn, tên, ngày tham gia).

Kích thước: khoảng mặc định 366 ngày trả một lần toàn bộ fact. Với vài sàn, vài trăm F1 và vài chục symbol là ổn; khi dữ liệu lớn hơn nhiều cần thu hẹp `from`/`to` hoặc thêm phân trang.

## 5. Vận hành

Migration `000005` tạo index thường (không `CONCURRENTLY`) trên `transactions` và `withdrawals`, nên khoá ghi các bảng này trong lúc build index. Chạy vào giờ thấp điểm.

## 6. Kiểm thử

- Unit: `cd services/admin-svc && go test ./...`
- Postgres thật: `make test-pg PG_TEST_DSN=...` (biến `ADMIN_PG_TEST_DSN`). `internal/http` kiểm tra phạm vi sàn trên từng endpoint, hóa đơn, thanh toán và ghi đồng thời; `internal/repository` kiểm tra số liệu: Test dựng một sàn có F0 > F1 > F2 (và một F2 chưa liên kết), agreement R1/R2, lệnh, clawback, hoa hồng, sao kê và lệnh rút, rồi so từng con số.
