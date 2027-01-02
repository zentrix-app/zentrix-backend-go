# Bảng phân quyền API

Ai được gọi API nào của `zentrix-backend-go`. Test `TestAccessPolicy` trong `cmd/server` đọc trực tiếp các bảng dưới đây và so với máy chủ thật: thêm API mà chưa khai quyền ở đây thì test báo lỗi.

- Token thành viên, token admin và refresh token là ba loại riêng, ký RS256. Dùng sai loại bị từ chối.
- Vai trò, phạm vi sàn và trạng thái khóa được đọc từ database ở mỗi request, không lấy từ token.
- Thiếu token hoặc token sai: `401`. Đúng token nhưng không đủ quyền: `403`.

## Công khai

Ai cũng gọi được. Chỉ gồm đăng nhập, kiểm tra sức khỏe và khóa công khai.

| Method | Path | Quyền | Ghi chú |
| --- | --- | --- | --- |
| GET | `/` | PUBLIC | Tên và trạng thái máy chủ |
| GET | `/health` | PUBLIC | Kiểm tra sức khỏe |
| GET | `/.well-known/jwks.json` | PUBLIC | Khóa công khai để kiểm token |
| POST | `/api/v1/auth/login` | PUBLIC | Giới hạn 20 lần/phút mỗi IP |
| POST | `/api/v1/auth/admin/login` | PUBLIC | Mật khẩu và mã 2FA; giới hạn 5 lần/phút mỗi IP; tắt khi có `ADMIN_LOGIN_EMAILS` |
| GET | `/api/v1/auth/admin/login/method` | PUBLIC | Cách đăng nhập admin của máy chủ: `PASSWORD` hoặc `EMAIL_CODE` |
| POST | `/api/v1/auth/admin/login/code` | PUBLIC | Gửi mã đăng nhập tới email admin; 5 mã mỗi 15 phút cho một email |
| POST | `/api/v1/auth/admin/login/verify` | PUBLIC | Đổi mã lấy phiên; mã sống 10 phút, dùng một lần, sai 5 lần thì hủy |
| POST | `/api/v1/auth/sso/authorize` | PUBLIC | Bắt đầu đăng nhập qua sàn |
| POST | `/api/v1/auth/sso/callback` | PUBLIC | Kết thúc đăng nhập qua sàn |
| POST | `/api/v1/auth/token/refresh` | PUBLIC | Cần refresh token hợp lệ |
| POST | `/api/v1/auth/logout` | PUBLIC | Thu hồi refresh token gửi kèm |

## Nội bộ hạ tầng

Không dùng token. Nginx trả `403` cho `/metrics`. `/swagger` tắt ở production, các môi trường khác ngoài máy lập trình cần `SWAGGER_USER` và `SWAGGER_PASSWORD`.

| Method | Path | Quyền | Ghi chú |
| --- | --- | --- | --- |
| GET | `/metrics` | INTERNAL | Prometheus đọc trong mạng Docker |
| GET | `/swagger` | INTERNAL | Tài liệu API |
| GET | `/swagger/` | INTERNAL | Tài liệu API |
| GET | `/swagger/index.html` | INTERNAL | Tài liệu API |
| GET | `/swagger/auth` | INTERNAL | Tài liệu API |
| GET | `/swagger/auth/*` | INTERNAL | Tài liệu API |
| GET | `/swagger/auth/flows/*` | INTERNAL | Sơ đồ luồng |
| GET | `/swagger/wallet` | INTERNAL | Tài liệu API |
| GET | `/swagger/wallet/*` | INTERNAL | Tài liệu API |
| GET | `/swagger/wallet/flows/*` | INTERNAL | Sơ đồ luồng |
| GET | `/swagger/payout` | INTERNAL | Tài liệu API |
| GET | `/swagger/payout/*` | INTERNAL | Tài liệu API |
| GET | `/swagger/payout/flows/*` | INTERNAL | Sơ đồ luồng |
| GET | `/swagger/notification` | INTERNAL | Tài liệu API |
| GET | `/swagger/notification/*` | INTERNAL | Tài liệu API |
| GET | `/swagger/notification/flows/*` | INTERNAL | Sơ đồ luồng |
| GET | `/swagger/admin` | INTERNAL | Tài liệu API |
| GET | `/swagger/admin/*` | INTERNAL | Tài liệu API |
| GET | `/swagger/admin/flows/*` | INTERNAL | Sơ đồ luồng |
| GET | `/swagger/ai` | INTERNAL | Tài liệu API |
| GET | `/swagger/ai/*` | INTERNAL | Tài liệu API |
| GET | `/swagger/ai/flows/*` | INTERNAL | Sơ đồ luồng |
| GET | `/swagger/partner` | INTERNAL | Tài liệu API |
| GET | `/swagger/partner/*` | INTERNAL | Tài liệu API |
| GET | `/swagger/partner/flows/*` | INTERNAL | Sơ đồ luồng |
| GET | `/swagger/compliance` | INTERNAL | Tài liệu API |
| GET | `/swagger/compliance/*` | INTERNAL | Tài liệu API |
| GET | `/swagger/compliance/flows/*` | INTERNAL | Sơ đồ luồng |

## Máy chủ gọi máy chủ

Cần `Bearer EMAIL_SERVICE_TOKEN`. Nginx trả `404` cho mọi request đến từ internet; broker gọi qua `http://127.0.0.1:8000` trên cùng VPS.

| Method | Path | Quyền | Ghi chú |
| --- | --- | --- | --- |
| GET | `/api/v1/notifications/service/templates/:key` | SERVICE | Mẫu email mã đăng nhập |
| POST | `/api/v1/notifications/service/logs` | SERVICE | Báo kết quả gửi |
| GET | `/api/v1/payouts/service/ledger` | SERVICE | Sổ lệnh đã ký cho vault-watchdog; dùng `Bearer PAYOUT_LEDGER_TOKEN` |

## Hệ thống của sàn (khóa API)

Cần `Bearer zx_live_...`, khóa do quản trị cấp cao tạo. Chỉ đọc, và chỉ dữ liệu của sàn sở hữu khóa. Khóa đã thu hồi hoặc token đăng nhập: `401`. Khóa thiếu quyền, hoặc sàn đang bị khóa: `403`. Quá 120 lần/phút mỗi khóa: `429` kèm `Retry-After`.

| Method | Path | Quyền | Ghi chú |
| --- | --- | --- | --- |
| GET | `/api/v1/partner/trades` | PARTNER_KEY | Lệnh; cần `trades:read` |
| GET | `/api/v1/partner/members` | PARTNER_KEY | Thành viên; cần `members:read` |
| GET | `/api/v1/partner/commissions` | PARTNER_KEY | Hoa hồng; cần `commissions:read` |
| GET | `/api/v1/partner/withdrawals` | PARTNER_KEY | Lệnh rút; cần `withdrawals:read` |

## Chỉ thành viên (F0, F1, F2)

Admin bị từ chối `403`. Thành viên chỉ thao tác trên dữ liệu của mình.

| Method | Path | Quyền | Ghi chú |
| --- | --- | --- | --- |
| GET | `/api/v1/auth/me` | MEMBER | Hồ sơ của mình |
| POST | `/api/v1/wallet/payout-wallets` | MEMBER | Đăng ký ví nhận tiền |
| POST | `/api/v1/wallet/payout-wallets/verify-otp` | MEMBER | Xác nhận ví bằng OTP |
| GET | `/api/v1/wallet/ledger` | MEMBER | Lịch sử số dư của mình |
| GET | `/api/v1/wallet/agreements/mine` | MEMBER | Tỷ lệ liên quan đến mình; F2 không nhận phần trăm nào |
| POST | `/api/v1/wallet/withdrawals/:id/cancel` | MEMBER | Hủy lệnh rút đang chờ duyệt của mình |
| DELETE | `/api/v1/wallet/payout-wallets/:id` | MEMBER | Xóa ví nhận tiền của mình |
| PATCH | `/api/v1/notifications/:id/read` | MEMBER | Đánh dấu đã đọc |
| POST | `/api/v1/notifications/read-all` | MEMBER | Đánh dấu đọc hết |
| GET | `/api/v1/notifications/preferences` | MEMBER | Xem lựa chọn nhận email |
| PUT | `/api/v1/notifications/preferences` | MEMBER | Bật, tắt email thông báo; thông báo bảo mật luôn gửi |
| POST | `/api/v1/ai/cashflow/briefing` | MEMBER | Tóm tắt dòng tiền |
| POST | `/api/v1/ai/cashflow/chat` | MEMBER | Hỏi đáp dòng tiền |
| GET | `/api/v1/kyc` | MEMBER | Trạng thái KYC của mình |
| POST | `/api/v1/kyc` | MEMBER | Gửi hồ sơ KYC |
| GET | `/api/v1/support/tickets` | MEMBER | Yêu cầu hỗ trợ của mình |
| POST | `/api/v1/support/tickets` | MEMBER | Tạo yêu cầu hỗ trợ |
| GET | `/api/v1/support/tickets/:id` | MEMBER | Một yêu cầu của mình |
| POST | `/api/v1/support/tickets/:id/messages` | MEMBER | Nhắn thêm |
| POST | `/api/v1/support/tickets/:id/close` | MEMBER | Đóng yêu cầu |

## Thành viên hoặc quản trị cấp cao

Thành viên làm cho chính mình; quản trị cấp cao làm thay và bị ghi nhật ký. Vận hành viên bị từ chối `403`.

| Method | Path | Quyền | Ghi chú |
| --- | --- | --- | --- |
| POST | `/api/v1/wallet/tree/register-trader` | MEMBER_OR_SUPER | Đăng ký vào cây |
| POST | `/api/v1/wallet/agreements/r1` | MEMBER_OR_SUPER | F0 đặt tỷ lệ cho F1 |
| POST | `/api/v1/wallet/agreements/r2` | MEMBER_OR_SUPER | F1 đặt tỷ lệ cho F2 |
| POST | `/api/v1/wallet/withdrawals/request` | MEMBER_OR_SUPER | Tạo lệnh rút |
| PUT | `/api/v1/wallet/auto-withdraw` | MEMBER_OR_SUPER | Cài rút tự động |

## Mọi người đã đăng nhập

Thành viên chỉ thấy dữ liệu của mình (F0 và F1 thấy thêm tuyến dưới). Admin chỉ thấy sàn được giao.

| Method | Path | Quyền | Ghi chú |
| --- | --- | --- | --- |
| GET | `/api/v1/wallet/tree/me` | SIGNED_IN | Vị trí của mình trong cây |
| GET | `/api/v1/wallet/tree/:tenantId/:tenantUserId` | SIGNED_IN | Tuyến dưới |
| GET | `/api/v1/wallet/agreements/r1/:tenantId/:f0Id/:f1Id` | SIGNED_IN | Chỉ F0 và F1 của thỏa thuận |
| GET | `/api/v1/wallet/agreements/r2/:tenantId/:f1Id` | SIGNED_IN | Chỉ F1 và F0 của F1 đó |
| GET | `/api/v1/wallet/agreements/history/:tenantId/:parentTenantUserId` | SIGNED_IN | Lịch sử tỷ lệ |
| GET | `/api/v1/wallet/balances/:tenantId/:tenantUserId` | SIGNED_IN | Số dư |
| GET | `/api/v1/wallet/payout-wallets/:tenantId/:tenantUserId` | SIGNED_IN | Ví nhận tiền |
| GET | `/api/v1/wallet/withdrawals` | SIGNED_IN | Lệnh rút |
| GET | `/api/v1/wallet/withdrawals/limits` | SIGNED_IN | Hạn mức rút |
| GET | `/api/v1/wallet/withdrawals/:tenantId/:tenantUserId` | SIGNED_IN | Lệnh rút của một người |
| GET | `/api/v1/wallet/auto-withdraw/:tenantId/:tenantUserId` | SIGNED_IN | Cài đặt rút tự động |
| GET | `/api/v1/wallet/trades` | SIGNED_IN | Lệnh giao dịch |
| GET | `/api/v1/wallet/trades/:ticket` | SIGNED_IN | Chi tiết lệnh |
| GET | `/api/v1/wallet/trades/:tenantId/:tenantUserId` | SIGNED_IN | Lệnh của một người |
| GET | `/api/v1/wallet/trades/:tenantId/:tenantUserId/:ticket` | SIGNED_IN | Chi tiết lệnh của một người |
| GET | `/api/v1/wallet/earnings/summary` | SIGNED_IN | Tổng thu nhập từ các lệnh đã trả cho mình |
| GET | `/api/v1/wallet/analytics/overview` | SIGNED_IN | Thống kê |
| GET | `/api/v1/wallet/analytics/overview/:tenantId/:tenantUserId` | SIGNED_IN | Thống kê của một người |
| GET | `/api/v1/analytics/overview` | SIGNED_IN | Thống kê |
| GET | `/api/v1/analytics/overview/:tenantId/:tenantUserId` | SIGNED_IN | Thống kê của một người |
| GET | `/api/v1/analytics/metrics` | SIGNED_IN | Thống kê |
| GET | `/api/v1/payouts/:withdrawal_id` | SIGNED_IN | Trạng thái chi trả |
| GET | `/api/v1/notifications` | SIGNED_IN | Hộp thông báo |

## Mọi admin

Vận hành viên và quản trị cấp cao, trong phạm vi sàn được giao. Thành viên bị từ chối `403`.

Tài khoản của sàn (`TENANT`) chỉ đọc dữ liệu của sàn mình và chỉ gọi được các API liệt kê trong `pkg/core/adminaccess/tenant.go`; mọi API khác trả `403`, kể cả API mới thêm.

| Method | Path | Quyền | Ghi chú |
| --- | --- | --- | --- |
| GET | `/api/v1/admin/tenants` | ADMIN | Danh sách sàn |
| GET | `/api/v1/admin/tenants/:id` | ADMIN | Một sàn |
| GET | `/api/v1/admin/tenants/:id/broker-tree` | ADMIN | Tuyến đại lý do sàn báo |
| GET | `/api/v1/admin/members` | ADMIN | Thành viên |
| GET | `/api/v1/admin/trading-accounts/unowned` | ADMIN | Tài khoản chưa có chủ |
| GET | `/api/v1/admin/trades` | ADMIN | Lệnh giao dịch |
| GET | `/api/v1/admin/withdrawals` | ADMIN | Lệnh rút |
| GET | `/api/v1/admin/withdrawals/summary` | ADMIN | Tổng lệnh rút |
| GET | `/api/v1/admin/statements` | ADMIN | Sao kê |
| GET | `/api/v1/admin/analytics` | ADMIN | Thống kê |
| GET | `/api/v1/admin/agents` | ADMIN | Đại lý |
| GET | `/api/v1/admin/activity` | ADMIN | Hoạt động |
| GET | `/api/v1/admin/settlements` | ADMIN | Kỳ thanh toán của sàn |
| GET | `/api/v1/admin/receivables` | ADMIN | Sàn còn phải trả |
| GET | `/api/v1/admin/settlement-automation` | ADMIN | Cách đối soát của từng sàn, ví nhận tiền |
| GET | `/api/v1/admin/deposits` | ADMIN | USDT ví treasury đã nhận |
| GET | `/api/v1/admin/reconciliation` | ADMIN | Đối chiếu sao kê |
| GET | `/api/v1/admin/ingest-failures` | ADMIN | Dữ liệu sàn bị từ chối |
| GET | `/api/v1/admin/notices` | ADMIN | Cảnh báo đang có |
| GET | `/api/v1/admin/audit-logs` | ADMIN | Nhật ký |
| GET | `/api/v1/admin/plans` | ADMIN | Gói dịch vụ |
| GET | `/api/v1/admin/subscriptions` | ADMIN | Thuê bao |
| GET | `/api/v1/admin/usage` | ADMIN | Mức dùng |
| GET | `/api/v1/admin/invoices` | ADMIN | Hóa đơn |
| GET | `/api/v1/admin/invoices/:id` | ADMIN | Một hóa đơn |
| GET | `/api/v1/admin/kyc` | ADMIN | Hồ sơ KYC, không có số giấy tờ |
| GET | `/api/v1/admin/kyc/:tenantUserId` | ADMIN | Xem hồ sơ KYC; mỗi lần xem đều ghi nhật ký |
| GET | `/api/v1/admin/kyc/:tenantUserId/documents/:kind` | ADMIN | Xem ảnh giấy tờ; mỗi lần xem đều ghi nhật ký |
| POST | `/api/v1/admin/kyc/:tenantUserId/approve` | ADMIN | Duyệt KYC |
| POST | `/api/v1/admin/kyc/:tenantUserId/reject` | ADMIN | Từ chối KYC |
| GET | `/api/v1/admin/support/tickets` | ADMIN | Yêu cầu hỗ trợ |
| GET | `/api/v1/admin/support/tickets/:id` | ADMIN | Một yêu cầu |
| POST | `/api/v1/admin/support/tickets/:id/messages` | ADMIN | Trả lời thành viên |
| POST | `/api/v1/admin/support/tickets/:id/close` | ADMIN | Đóng yêu cầu |
| GET | `/api/v1/admin/feature-flags` | ADMIN | Cờ tính năng |
| GET | `/api/v1/auth/admin/me` | ADMIN | Hồ sơ admin |
| POST | `/api/v1/auth/admin/me/password` | ADMIN | Đổi mật khẩu của mình |
| GET | `/api/v1/auth/admin/tenants/:id/connection` | ADMIN | Kết nối sàn, không trả khóa bí mật |
| POST | `/api/v1/wallet/members/:tenantId/:tenantUserId/suspend` | ADMIN | Tạm khóa thành viên, vẫn nhận hoa hồng |
| POST | `/api/v1/wallet/members/:tenantId/:tenantUserId/activate` | ADMIN | Mở khóa thành viên |
| POST | `/api/v1/wallet/accounts/:tenantId/:tenantUserId/freeze` | ADMIN | Khóa ví |
| POST | `/api/v1/wallet/accounts/:tenantId/:tenantUserId/unfreeze` | ADMIN | Mở khóa ví |
| GET | `/api/v1/wallet/accounts/:tenantId/:tenantUserId/ledger` | ADMIN | Sổ cái |
| POST | `/api/v1/wallet/withdrawals/:id/approve` | ADMIN | Duyệt lệnh rút; trên `OPERATOR_APPROVAL_MAX` cần cấp cao |
| POST | `/api/v1/wallet/withdrawals/:id/reject` | ADMIN | Từ chối lệnh rút |
| POST | `/api/v1/wallet/withdrawals/:id/confirm` | ADMIN | Chốt đã trả; bỏ qua kiểm tra blockchain cần cấp cao |
| POST | `/api/v1/wallet/withdrawals/:id/fail` | ADMIN | Hoàn tiền; bỏ qua kiểm tra blockchain cần cấp cao |
| POST | `/api/v1/wallet/ingest-failures/:id/retry` | ADMIN | Chạy lại dữ liệu bị từ chối |
| POST | `/api/v1/wallet/ingest-failures/:id/ignore` | ADMIN | Bỏ qua dữ liệu bị từ chối, cần lý do |
| GET | `/api/v1/payouts/hot-wallet/balance` | ADMIN | Chỉ admin thấy mọi sàn |
| POST | `/api/v1/notifications/preview` | ADMIN | Xem trước mẫu |

## Chỉ quản trị cấp cao

Mọi thay đổi đều ghi nhật ký.

| Method | Path | Quyền | Ghi chú |
| --- | --- | --- | --- |
| GET | `/api/v1/admin/system` | SUPER_ADMIN | Phiên bản, hạn mức rút, cảnh báo và sao lưu; chỉ xem |
| GET | `/api/v1/admin/solvency` | SUPER_ADMIN | Vault so với số phải trả |
| GET | `/api/v1/admin/platform-fees` | SUPER_ADMIN | Mức phí Zentrix của một sàn |
| GET | `/api/v1/admin/platform-wallet` | SUPER_ADMIN | Số dư ví Zentrix |
| GET | `/api/v1/admin/platform-wallet/ledger` | SUPER_ADMIN | Sổ cái ví Zentrix |
| GET | `/api/v1/admin/platform-wallet/transfers` | SUPER_ADMIN | Các lần chuyển sang ví riêng của Zentrix |
| POST | `/api/v1/admin/plans` | SUPER_ADMIN | Tạo gói |
| PATCH | `/api/v1/admin/plans/:id` | SUPER_ADMIN | Sửa gói |
| DELETE | `/api/v1/admin/plans/:id` | SUPER_ADMIN | Xóa gói |
| PUT | `/api/v1/admin/subscriptions/:tenantId` | SUPER_ADMIN | Đặt thuê bao |
| DELETE | `/api/v1/admin/subscriptions/:tenantId` | SUPER_ADMIN | Hủy thuê bao |
| GET | `/api/v1/admin/billing/overview` | SUPER_ADMIN | Tổng quan doanh thu |
| POST | `/api/v1/admin/invoices/generate` | SUPER_ADMIN | Tạo hóa đơn |
| POST | `/api/v1/admin/invoices/:id/send` | SUPER_ADMIN | Gửi hóa đơn |
| POST | `/api/v1/admin/invoices/:id/void` | SUPER_ADMIN | Hủy hóa đơn |
| POST | `/api/v1/admin/invoices/:id/payments` | SUPER_ADMIN | Ghi nhận thanh toán |
| PATCH | `/api/v1/admin/feature-flags/:key` | SUPER_ADMIN | Bật tắt cờ |
| PUT | `/api/v1/admin/feature-flags/:key/overrides/:tenantId` | SUPER_ADMIN | Cờ riêng của sàn |
| DELETE | `/api/v1/admin/feature-flags/:key/overrides/:tenantId` | SUPER_ADMIN | Bỏ cờ riêng |
| GET | `/api/v1/admin/emails/templates` | SUPER_ADMIN | Mẫu email |
| PUT | `/api/v1/admin/emails/templates/:key/content` | SUPER_ADMIN | Sửa mẫu |
| DELETE | `/api/v1/admin/emails/templates/:key/content` | SUPER_ADMIN | Khôi phục mẫu |
| PUT | `/api/v1/admin/emails/templates/:key/enabled` | SUPER_ADMIN | Bật tắt loại email |
| POST | `/api/v1/admin/emails/templates/:key/preview` | SUPER_ADMIN | Xem trước |
| POST | `/api/v1/admin/emails/templates/:key/test` | SUPER_ADMIN | Gửi thử |
| GET | `/api/v1/admin/emails/logs` | SUPER_ADMIN | Lịch sử gửi |
| POST | `/api/v1/admin/emails/logs/:id/resend` | SUPER_ADMIN | Gửi lại |
| GET | `/api/v1/admin/emails/settings` | SUPER_ADMIN | Người gửi |
| PUT | `/api/v1/admin/emails/settings` | SUPER_ADMIN | Đổi người gửi |
| POST | `/api/v1/auth/admin/tenants` | SUPER_ADMIN | Thêm sàn |
| PATCH | `/api/v1/auth/admin/tenants/:id` | SUPER_ADMIN | Sửa sàn |
| POST | `/api/v1/auth/admin/tenants/:id/sso/check` | SUPER_ADMIN | Thử cấu hình SSO đã lưu |
| PUT | `/api/v1/auth/admin/tenants/:id/connection` | SUPER_ADMIN | Sửa kết nối sàn |
| POST | `/api/v1/auth/admin/tenants/:id/connection/webhook-secret` | SUPER_ADMIN | Đổi khóa webhook |
| GET | `/api/v1/auth/admin/admins` | SUPER_ADMIN | Danh sách admin |
| POST | `/api/v1/auth/admin/admins` | SUPER_ADMIN | Thêm admin |
| PATCH | `/api/v1/auth/admin/admins/:id` | SUPER_ADMIN | Sửa quyền admin |
| POST | `/api/v1/auth/admin/admins/:id/reset-credentials` | SUPER_ADMIN | Đặt lại mật khẩu và 2FA |
| POST | `/api/v1/wallet/trades/ingest` | SUPER_ADMIN | Nhập lệnh |
| POST | `/api/v1/wallet/trades/clawback` | SUPER_ADMIN | Nhập thu hồi |
| POST | `/api/v1/wallet/settlements` | SUPER_ADMIN | Tạo kỳ thanh toán của sàn |
| POST | `/api/v1/wallet/settlements/:id/payments` | SUPER_ADMIN | Ghi nhận sàn trả tiền; chưa mở khóa hoa hồng |
| DELETE | `/api/v1/wallet/settlements/:id/payments/:paymentId` | SUPER_ADMIN | Hủy khoản ghi nhầm khi kỳ còn mở |
| POST | `/api/v1/wallet/settlements/:id/release` | SUPER_ADMIN | Duyệt tiền sàn trả và mở khóa hoa hồng |
| DELETE | `/api/v1/wallet/settlements/:id` | SUPER_ADMIN | Xóa kỳ chưa nhận tiền |
| PUT | `/api/v1/wallet/settlement-rules/:tenantId` | SUPER_ADMIN | Đặt cách đối soát của sàn |
| POST | `/api/v1/wallet/broker-wallets` | SUPER_ADMIN | Đăng ký ví sàn dùng để trả tiền |
| DELETE | `/api/v1/wallet/broker-wallets/:id` | SUPER_ADMIN | Gỡ ví của sàn |
| POST | `/api/v1/wallet/deposits/:id/ignore` | SUPER_ADMIN | Bỏ qua khoản không phải của sàn nào |
| POST | `/api/v1/wallet/deposits/:id/restore` | SUPER_ADMIN | Khôi phục khoản đã bỏ qua |
| PUT | `/api/v1/wallet/platform-fees/:tenantId` | SUPER_ADMIN | Đặt phí Zentrix theo lot của một symbol |
| DELETE | `/api/v1/wallet/platform-fees/:tenantId` | SUPER_ADMIN | Ngừng mức phí của một symbol |
| POST | `/api/v1/wallet/platform-transfers` | SUPER_ADMIN | Ghi lần chuyển sang ví riêng của Zentrix |
| POST | `/api/v1/wallet/platform-transfers/:id/void` | SUPER_ADMIN | Hủy lần chuyển ghi nhầm, cần lý do |
| POST | `/api/v1/wallet/accounts/:tenantId/:tenantUserId/adjust` | SUPER_ADMIN | Điều chỉnh số dư |
| POST | `/api/v1/notifications/test-send` | SUPER_ADMIN | Gửi thử thông báo |
| GET | `/api/v1/admin/partner/:tenantId/keys` | SUPER_ADMIN | Khóa API của sàn |
| POST | `/api/v1/admin/partner/:tenantId/keys` | SUPER_ADMIN | Tạo khóa; khóa chỉ hiện một lần |
| DELETE | `/api/v1/admin/partner/:tenantId/keys/:id` | SUPER_ADMIN | Thu hồi khóa |
| GET | `/api/v1/admin/partner/:tenantId/webhooks` | SUPER_ADMIN | Webhook của sàn |
| POST | `/api/v1/admin/partner/:tenantId/webhooks` | SUPER_ADMIN | Thêm webhook; khóa ký chỉ hiện một lần |
| PATCH | `/api/v1/admin/partner/:tenantId/webhooks/:id` | SUPER_ADMIN | Sửa, bật tắt webhook |
| DELETE | `/api/v1/admin/partner/:tenantId/webhooks/:id` | SUPER_ADMIN | Xóa webhook |
| POST | `/api/v1/admin/partner/:tenantId/webhooks/:id/rotate-secret` | SUPER_ADMIN | Đổi khóa ký |
| POST | `/api/v1/admin/partner/:tenantId/webhooks/:id/test` | SUPER_ADMIN | Gửi thử |
| GET | `/api/v1/admin/partner/:tenantId/deliveries` | SUPER_ADMIN | Lịch sử gửi webhook |
| POST | `/api/v1/admin/partner/:tenantId/deliveries/:id/retry` | SUPER_ADMIN | Gửi lại |

## Broker (`zentrix-broker`)

Phần này không nằm trong test ở trên vì là repo khác; quyền được khai ở `backend/internal/http/routes.go` và `backend/cmd/broker-sim`.

| Đường dẫn | Ai gọi được |
| --- | --- |
| `GET /api/v1/brokers`, `GET /health` | Công khai |
| `POST /api/v1/brokers/webhooks/:broker` | Sàn, bằng chữ ký HMAC và thời gian |
| `POST /api/v1/brokers/:broker/statements/pull` | Quản trị cấp cao và nhân viên vận hành, trong phạm vi sàn |
| `GET /api/v1/brokers/statements/schedule` | Mọi admin |
| `POST /api/v1/brokers/:broker/statements`, `POST /api/v1/brokers/reports/csv` | Chỉ quản trị cấp cao |
| `POST /api/v1/brokers/ingest-failures/:id/retry` | Quản trị cấp cao và nhân viên vận hành, trong phạm vi sàn |
| `GET`, `POST /api/v1/brokers/:broker/submissions` | Mọi admin trong phạm vi sàn, kể cả tài khoản của chính sàn (TENANT) |
| `POST /api/v1/brokers/submissions/:id/approve`, `/reject` | Chỉ quản trị cấp cao |
| broker-sim `/sim/*` | Người có `SIM_ADMIN_TOKEN` |
| broker-sim `GET /statements` | broker-svc, bằng `SIM_STATEMENT_TOKEN` |
| broker-sim `/authorize`, `/token`, `/jwks`, `/.well-known/*` | Công khai, đăng nhập bằng mã gửi về email |
