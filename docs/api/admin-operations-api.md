# API vận hành cho Admin (v1)

> Bổ sung ngày 22/12/2026, đi kèm migration `000006` đến `000026`. Các quy tắc nghiệp vụ mới ở đây **(mới)** cần Product Owner xác nhận.
> Bổ sung ngày 24/12/2026: mục 9 đến 14, đi kèm migration `000028` đến `000046`.
> API chỉ đọc sẵn có: xem [`admin-read-api.md`](./admin-read-api.md).

## 1. Quy ước

- Mọi route cần admin access token. Quyền đọc từ database ở **mỗi request** (`pkg/core/adminaccess`), nên khóa admin có hiệu lực ngay.
- `SUPER_ADMIN`: toàn quyền. `OPERATOR`: chỉ các sàn được giao (`all_tenants` hoặc `admin_tenant_scopes`). Ngoài phạm vi: `403` với một tài nguyên, bị lọc bỏ trong danh sách.
- **(24/12)** `TENANT`: tài khoản của sàn, chỉ gọi được các route liệt kê trong `pkg/core/adminaccess/tenant.go`, luôn giới hạn theo sàn được giao. Route mới mặc định bị chặn (`403`) cho tới khi thêm vào danh sách.
- Ký hiệu cột Quyền: **S** = chỉ SUPER_ADMIN, **T** = SUPER_ADMIN hoặc OPERATOR có quyền trên sàn đó. **V** = T và thêm TENANT của sàn đó. **M** = thành viên, dữ liệu của chính mình.
- Mọi thao tác ghi thêm một dòng `admin_audit_logs` trong **cùng transaction**. Không ghi secret, mật khẩu, TOTP vào nhật ký.
- Tiền, lot, % là chuỗi thập phân. JSON dùng `snake_case`, bọc trong `data` như các API hiện có; danh sách có `pagination` dùng `page`, `page_size`.
- Lỗi: `400` sai định dạng, `403` thiếu quyền, `404` không có, `409` sai trạng thái hoặc trùng, `422` sai quy tắc nghiệp vụ.

## 2. Lệnh rút (wallet-svc)

| Endpoint | Quyền | Body / Kết quả |
| :--- | :--- | :--- |
| `GET /wallet/withdrawals/limits` | user, admin | `{min_amount, max_amount, approval_threshold, fee}`; `max_amount` là hạn mức thật (nhỏ hơn giữa cấu hình ví và vault). User có thêm `auto_approve_remaining`: số còn rút được mà chưa cần duyệt (`null` khi tắt duyệt tay); admin không có trường này |
| `POST /wallet/withdrawals/:id/approve` | T | Không body. `PENDING_APPROVAL` → `PENDING`, lúc này mới gửi cho payout-svc. **(mới)** `403` khi chính admin này đã tạo lệnh thay thành viên, hoặc là người lưu cài đặt rút tự động đã sinh ra lệnh |
| `POST /wallet/withdrawals/:id/reject` | T | `{reason}`. `PENDING_APPROVAL` → `FAILED`, hoàn tiền |
| `POST /wallet/withdrawals/:id/confirm`, `/fail` | T | Như cũ, chỉ cho `NEEDS_REVIEW`; `/fail` bắt buộc `{reason}` không trống, tối đa 500 ký tự. **(mới)** Cả hai kiểm tra blockchain trước (xem dưới). `{override_chain_check: true}` chỉ **S** |
| `POST /wallet/withdrawals/request`, `PUT /wallet/auto-withdraw` | user, S | **(mới)** OPERATOR bị từ chối `403`; SUPER_ADMIN làm thay thì có nhật ký |

- **(mới)** Lệnh vào `PENDING_APPROVAL` (tiền đã giữ, chưa gửi đi đâu) khi số tiền của nó **cộng các lệnh khác của user đó tạo trong 24 giờ qua** lớn hơn `WITHDRAWAL_APPROVAL_THRESHOLD` (mặc định `100`, `0` = tắt duyệt tay). Không cộng lệnh `FAILED` và lệnh đã được admin duyệt. Tính chung lệnh tay và lệnh tự động.
- **(mới)** Lệnh vượt `max_amount` bị từ chối ngay (`422`), không giữ tiền.
- `PENDING_APPROVAL` khác `NEEDS_REVIEW`: loại sau có thể đã lên chain.
- **(mới)** Mọi thao tác tiền của admin ở mục 2 và 3 (`approve`, `reject`, `confirm`, `fail`, `freeze`, `unfreeze`, `adjust`) cần `Content-Type: application/json`, kể cả khi không có body; khác thì `415`.
- **(mới)** `/fail` hỏi payout-svc trước khi hoàn tiền. Chỉ được hoàn khi đã qua hạn chót (deadline ký trong giao dịch) hoặc giao dịch đã thất bại trên chain, **và** vault trả lời `isPaid(payoutId) = false` tại một block đã đủ xác nhận. Không thấy receipt thì **không** coi là chưa trả.
- **(mới)** `/confirm` hỏi payout-svc xem `tx_hash` có đúng là giao dịch trả lệnh này không: giao dịch thành công, đủ số block xác nhận, và có sự kiện `PaidOut` của vault khớp mã lệnh, địa chỉ nhận, số tiền W và số thực nhận. Khi khớp, số block lấy từ chain thay cho `block_number` gửi lên. Gọi lại với lệnh đã `CONFIRMED` không đổi gì.
- **(mới)** Bị chặn thì trả `409` kèm `code`, không đọc được blockchain thì `503` `chain_unreadable`. Không đọc được dữ liệu của chính hệ thống thì `503` `payout_unreadable`. SUPER_ADMIN gửi `override_chain_check: true` để bỏ qua, nhưng chỉ với các `code` cho phép ở bảng dưới; `code` không cho phép vẫn trả đúng `409` như khi không gửi. OPERATOR gửi thì `403` `override_needs_super_admin`. Nhật ký ghi `chain_check` = `passed` hoặc `overridden`, kèm `chain_result`.

| HTTP | `code` | Ở đâu | Ý nghĩa | Bỏ qua được |
| :--- | :--- | :--- | :--- | :--- |
| `409` | `transfer_paid` | `/fail` | Vault đã trả lệnh này | Không |
| `409` | `transfer_can_still_land` | `/fail`, `/confirm` | Giao dịch của hệ thống vẫn có thể thành công, chờ qua hạn chót rồi thử lại | Không |
| `409` | `transaction_failed` | `/confirm` | Giao dịch đã thất bại trên chain | Không |
| `409` | `transaction_not_final` | `/confirm` | Đúng giao dịch nhưng chưa đủ block, thử lại sau một phút | Không |
| `409` | `transaction_not_found` | `/confirm` | Không thấy giao dịch (sai mã, hoặc node đã xóa receipt cũ) | Có |
| `409` | `payment_mismatch` | `/confirm` | Giao dịch không trả lệnh này từ vault (ví dụ đã trả tay từ ví khác) | Có |
| `409` | `payout_record_missing` | `/fail` | payout-svc không có dữ liệu của lệnh | Có |
| `409` | `payout_vault_unverifiable` | `/fail`, `/confirm` | Không biết vault mà giao dịch đã ký cho (lệnh ký trước khi có cột này), hoặc vault ở chain khác. Tự kiểm tra theo mục “Lệnh không lưu vault” bên dưới rồi mới bỏ qua | Có |
| `503` | `chain_unreadable` | `/fail`, `/confirm` | Không đọc được blockchain | Có |
| `503` | `payout_unreadable` | `/fail`, `/confirm` | Không đọc được dữ liệu của chính hệ thống (database, hoặc payout-svc chưa kết nối), nên không biết giao dịch còn có thể thành công không. Thử lại sau | Không |

- **(mới)** Hệ thống hỏi đúng vault và chain đã ký cho lệnh (`payout_transactions.vault_address`, `chain_id`), không hỏi vault đang cấu hình. `/confirm` nhận sự kiện `PaidOut` từ vault đã ký, từ vault đang cấu hình, hoặc từ chính giao dịch hệ thống đã ký.
- **(mới)** `payout_vault_unverifiable` chỉ xuất hiện sau hạn chót (hoặc khi giao dịch đã thất bại trên chain); trước đó là `transfer_can_still_land`. Lệnh trả qua vault mà không lưu hạn chót thì tính hạn dài nhất từng ký: 7 ngày kể từ lúc gửi. Mốc 7 ngày **không** đúng với lệnh chuyển token trực tiếp (chế độ `bsc` không có vault, commit `49ca6a2` đến `ab0532f`): giao dịch đó không có hạn chót.
- **(mới)** `/fail` với lệnh không lưu vault: hệ thống hỏi vault đang cấu hình. Vault nói **đã trả** thì chắc chắn, trả `transfer_paid`, không bỏ qua được. Vault nói **chưa trả** thì không chứng minh gì (có thể đã trả từ vault khác hoặc chuyển trực tiếp): vẫn là `payout_vault_unverifiable`, câu trả lời nằm trong `message` và trong `vault_paid` của nhật ký. Hệ thống không bao giờ tự hoàn tiền từ câu trả lời này.
- **(mới) Lệnh không lưu vault, cách xử lý.** Danh sách: câu SQL ở mục 14c của [`schema.md`](../database/schema.md). Tra `tx_hash` trên BscScan trước:
  - Thành công và chuyển đúng số thực nhận tới đúng địa chỉ: `/confirm`. Chuyển trực tiếp không có sự kiện của vault nên bị `payment_mismatch`; SUPER_ADMIN bỏ qua.
  - Thất bại: tiền chưa đi, `/fail` và SUPER_ADMIN bỏ qua.
  - Không thấy, giao dịch gọi vault: hỏi `isPaid(payoutId)` của đúng vault lúc ký.
  - Không thấy, chuyển trực tiếp, hoặc không biết là loại nào: **không dùng `isPaid`**, vì hàm này trả “chưa trả” cả khi chuyển trực tiếp đã thành công. Xem nonce của ví nóng: đã có giao dịch được ký **sau** lệnh này (nonce bằng hoặc lớn hơn) vào block đủ xác nhận, mà `tx_hash` vẫn không có trên chain, thì nonce đã bị giao dịch khác dùng và lệnh này không thể thành công nữa: hoàn được. Chưa có thì giao dịch vẫn có thể thành công bất cứ lúc nào: chờ ví nóng dùng hết nonce đó rồi tra lại.
- **(mới)** Khi `/confirm` bị chặn nhưng bỏ qua được, `message` ghi thêm vault nói lệnh đã trả hay chưa, nếu đọc được (`/fail`: chỉ với lệnh không lưu vault). Khi bỏ qua, nhật ký ghi `vault_paid` = `true`, `false`, hoặc `null` (không có câu trả lời).

**(mới) Mã lỗi.** Khi từ chối, `approve`, `reject`, `confirm`, `fail`, `freeze`, `unfreeze`, `adjust` trả thêm trường `code` cạnh `message`. Giao diện dựa vào `code`, không dựa vào `message`; mã đã có không đổi tên. Lỗi chung (thiếu quyền trên sàn, sai JSON, `415`, `500`) không có `code`.

| HTTP | `code` |
| :--- | :--- |
| `400` | `invalid_reason`, `invalid_adjustment`, `invalid_idempotency_key` |
| `403` | `own_withdrawal` (admin này đã tạo lệnh, hoặc đặt rút tự động sinh ra lệnh), `above_operator_limit` (xem mục 11), `override_needs_super_admin` |
| `404` | `withdrawal_not_found` |
| `409` | `withdrawal_state_changed`, `wallet_already_frozen`, `wallet_not_frozen`, `idempotency_key_conflict` |
| `422` | `above_max_amount`, `withdrawals_disabled`, `member_suspended`, `wallet_frozen`, `negative_balance`, `balance_below_zero`, `kyc_required`, `payout_wallet_cooling_down` (hai mã sau: xem mục 11) |

- **(mới)** Thành viên, user hoặc sàn không `ACTIVE`: không tạo được lệnh rút (kể cả tự động, kể cả admin tạo thay) và **không duyệt được** lệnh đang chờ (`422`). Vẫn từ chối được để hoàn tiền; mở khóa lại thì duyệt được.
- Lệnh rút trả thêm `source` (`MANUAL`/`AUTO`), `approved_by`, `approved_at`. `approved_by`, `reviewed_by` và **(mới)** `requested_by_admin` (admin làm thay thành viên) chỉ trả cho admin.

## 3. Ví (wallet-svc)

| Endpoint | Quyền | Body |
| :--- | :--- | :--- |
| `POST /wallet/accounts/:tenantId/:tenantUserId/freeze` | T | `{reason}` |
| `POST /wallet/accounts/:tenantId/:tenantUserId/unfreeze` | T | `{reason}` |
| `POST /wallet/accounts/:tenantId/:tenantUserId/adjust` | S | `{amount, reason, idempotency_key}`; `amount` có dấu, khác 0, tối đa 6 số lẻ |
| `GET /wallet/accounts/:tenantId/:tenantUserId/ledger` | T | Sổ cái có phân trang |

- Ví khóa: không tạo lệnh rút mới (kể cả tự động), vẫn nhận hoa hồng và clawback. Lệnh đang chạy không bị ảnh hưởng.
- **(mới)** Điều chỉnh trừ không được làm Khả dụng âm. Mỗi lần ghi một dòng sổ cái `ADJUSTMENT`, tham chiếu `ADMIN`.
- `GET /wallet/balances/...` trả thêm `status`, `frozen_reason` (`frozen_reason` chỉ cho admin).

## 3b. Cây, lệnh giao dịch và ví nhận tiền (wallet-svc) **(mới)**

| Endpoint | Quyền | Quy tắc |
| :--- | :--- | :--- |
| `POST /wallet/trades/ingest`, `/wallet/trades/clawback` | S | Cần `Content-Type: application/json` (`415`). `ingest` từ chối (`400`) khi tài khoản giao dịch thuộc sàn khác, hoặc `tenant_user_id` không đúng chủ tài khoản. Tài khoản chưa có chủ thì để trống `tenant_user_id` |
| `POST /wallet/tree/register-trader` | user, S | Chỉ SUPER_ADMIN tạo được thành viên mới; OPERATOR bị từ chối `403` |
| `POST /wallet/agreements/r1`, `/wallet/agreements/r2` | user, S | OPERATOR bị từ chối `403` |
| `POST /wallet/payout-wallets`, `/wallet/payout-wallets/verify-otp` | user | Admin bị từ chối `403`. `429` khi vượt giới hạn OTP (user-spec §5) |

- **Loại tiền** của `ingest` và `clawback`: chỉ `USD` hoặc `USC` (100 USC = 1 USD, không phân biệt hoa thường), khác: `400`. Thu hồi phải cùng loại tiền với lệnh gốc, nếu không `400`.
- **Gửi lại** cùng mã và cùng nội dung: `200`, không cộng/trừ lần hai, kể cả gửi song song. Mã đã dùng cho giao dịch khác (khác loại, tài khoản, lệnh gốc hoặc số tiền): `409`; sự kiện từ sàn thì ghi log và bỏ qua, không chặn hàng đợi.
- Người dùng gọi `tree/...` không thấy `tree_path`, và không thấy ID tuyến trên của chính mình (`tree/me`, node `viewer`). `parent_tenant_user_id` chỉ có ở node tuyến dưới. Admin vẫn thấy đủ.
- **(mới)** Chi tiết lệnh: mọi số tiền là USD và `currency` luôn là `USD`, kể cả tài khoản cent.
- **(mới)** Chi tiết lệnh và phân tích lấy tên sàn (`broker`) từ sàn của chính lệnh hoặc thành viên đó. Không còn trường `brokerUrl` vì hệ thống chưa lưu địa chỉ web của sàn.
- Chi tiết lệnh: `clawback.amount` là **tổng** mọi lần thu hồi, `reference`, `reason` và `at` theo lần gần nhất. `reason` là mã lý do sàn gửi, rỗng với thu hồi có từ trước khi hệ thống lưu lý do.
- **(mới)** `GET /wallet/analytics/overview`: số liệu là số thật, không tính được thì **bỏ trường**, không điền số mặc định. Trường có thể vắng: `metrics.totalVolumeChangePercent`, `metrics.actualProfitChangePercent`, `commission.changePct` (kỳ trước không dương), `topAgents[].r1Rate`, `split.r2Rate` (chưa có deal; `0` là deal 0% thật), `split.sampleTicket` (chưa có lệnh), `actions[].keepPct` (chỉ có ở `unlinked`), `actions[].linkedThisMonth` (chỉ có ở `invite`, có cả khi bằng `0`). `metrics.totalVolume` là khối lượng **30 ngày gần nhất**, cùng kỳ với phần trăm thay đổi. **(24/12)** `metrics.actualProfit` là hoa hồng trừ thu hồi trong **30 ngày gần nhất**, gồm cả phần Chờ đối soát, không còn là số dư khả dụng. `linkedThisMonth` đếm theo tháng giờ Việt Nam. Lỗi đọc dữ liệu trả `500`, không trả số `0`.
- **(26/12)** `GET /wallet/analytics/overview`: khi người xem là F0, có thêm `network` tính trong **30 ngày gần nhất** của cây F0 đó. `traders` là số F2 đang hoạt động (gồm người đứng thẳng dưới F0), `activeTraders` là số người trong đó có lệnh đóng trong kỳ, `clawbackAmount` là tổng rebate sàn thu hồi (USD, số dương, tính theo lúc nhận thu hồi). F1 và F2 không nhận trường này.
- **(mới)** `GET /wallet/tree/:tenantId/:tenantUserId` khi người xem là F0 (hoặc admin được xem sàn, mở theo F0): mỗi F1 trong `downlines` có `branch_rebate` (rebate gộp của nhánh, gồm lệnh của chính F1, từ lúc gắn, đã trừ clawback) và `viewer_commission` (phần F0 đã nhận từ các lệnh đó); mỗi người trong `unlinked` (F2 đứng thẳng dưới F0, không có đại lý) có `viewer_commission`. F1 và F2 không bao giờ nhận hai trường này, kể cả dạng `null`. `splitRates`, `traderRate` bị bỏ trống khi lệnh không chia theo giao kèo.
- **(26/12)** Không có thao tác admin nào tạo F0, gắn tuyến, chuyển nhánh hay thay F0: cây chỉ đến từ dữ liệu sàn (`tier`, `parent_client_id`, xem `broker-data-contract.md`). Theo dõi ở `GET /admin/tenants/:id/broker-tree` (`admin-read-api.md`). Mỗi node của cây có `signed_in`: `false` khi sàn đã xếp người đó vào cây nhưng họ chưa đăng nhập Zentrix; tiền vẫn được ghi vào ví của họ.
- Lỗi nội bộ (database, mạng) không bao giờ trả chi tiết: `500` với thông báo chung, hoặc `400` khi giá trị gửi lên không lưu được.

## 4. Tự động rút (wallet-svc)

- Worker chạy định kỳ: cấu hình `enabled`, cờ `auto_withdraw` và `withdrawals` đang bật, ví ACTIVE, Khả dụng ≥ ngưỡng, không có lệnh nào đang chạy → tạo lệnh rút `source = AUTO` với `min(Khả dụng, max_amount)`.
- Qua đúng các kiểm tra của lệnh tay, gồm cả ngưỡng duyệt. Tối đa một lệnh tự động mỗi người mỗi ngày (UTC), kể cả nhiều server cùng chạy.
- `GET /wallet/auto-withdraw/...` trả thêm `last_attempt_at`, `last_error`, `available` (`false` khi cờ tắt).

## 5. Sàn (auth-svc, prefix `/auth/admin`)

| Endpoint | Quyền | Body / Kết quả |
| :--- | :--- | :--- |
| `POST /auth/admin/tenants` | S | `{code, name, sso_issuer?, sso_client_id?, sso_client_secret?}` → sàn mới ở `SUSPENDED`. Không cần F0: F0 xuất hiện khi sàn báo |
| `PATCH /auth/admin/tenants/:id` | S | `{name?, status?, sso_issuer?, sso_client_id?, sso_client_secret?}` |
| `GET /auth/admin/tenants/:id/connection` | T | `{sso: {issuer, client_id, has_secret, redirect_uris, redirect_shared_with}, webhook: {url_path, has_secret}, statement: {url, has_token}, enabled, updated_at}` |
| `POST /auth/admin/tenants/:id/sso/check` | S | Thử cấu hình SSO đã lưu, trả `{result}` |
| `PUT /auth/admin/tenants/:id/connection` | S | `{statement_url?, statement_token?, enabled?}` |
| `POST /auth/admin/tenants/:id/connection/webhook-secret` | S | Sinh secret mới, trả `{webhook_secret}` **một lần duy nhất** |

- `code`: `^[a-z0-9][a-z0-9-]{1,49}$`, trừ `new` (trùng đường dẫn UI, `400`), không đổi được sau khi tạo. URL SSO và sao kê phải là `https` ngoài môi trường local; tên miền có ký tự ngoài ASCII phải nhập dạng punycode (`xn--...`), nếu không `422`.
- Sàn không `ACTIVE`: chặn đăng nhập SSO mới và làm mới token. Kích hoạt cần đủ SSO.
- **Đổi `sso_issuer`**: `409` khi sàn đã có thành viên (kể cả xóa trống), vì thành viên được nhận diện bằng `sub` của nhà cung cấp cũ. Nếu đang lưu secret thì phải gửi kèm `sso_client_secret`, thiếu: `422`; `""` = client công khai, xóa secret cũ. Gửi lại đúng issuer hiện tại không tính là đổi.
- Đổi issuer hoặc `sso_client_id`: mọi refresh token của thành viên sàn đó hết hiệu lực, lần đăng nhập SSO đang dở phải làm lại. Access token cấp trước lúc đổi bị từ chối (401) ở request kế tiếp; khóa sàn, thành viên hoặc user trả 403 ngay (`pkg/core/useraccess`).
- **Đổi origin (scheme, host, port) của `statement_url`** khi đang lưu token: phải gửi kèm `statement_token` (`""` = không dùng token), thiếu: `422`. Xóa URL (`""`) xóa luôn token.
- `sso_client_secret` hoặc `statement_token` chỉ gồm khoảng trắng: `422`.
- `GET connection` với OPERATOR: `statement.url` bị bỏ userinfo, query và fragment; `sso.redirect_shared_with` luôn rỗng.
- `sso.redirect_uris`: các callback sàn phải đăng ký cho Zentrix. `sso.redirect_shared_with`: mã các sàn `ACTIVE` đang dùng chung callback, khác rỗng thì kích hoạt sẽ trả `422`.
- **Thử SSO** (`sso/check`): đọc discovery, rồi gửi một mã đăng nhập giả tới token endpoint để xem sàn có từ chối client không. Không đăng nhập ai, không lưu gì, luôn `200` khi đã thử; chưa lưu issuer hoặc client id thì `422`. `result`: `OK`, `UNREACHABLE` (không kết nối được), `BAD_DISCOVERY` (không có discovery hợp lệ đúng issuer này), `CLIENT_REJECTED` (sai client id hoặc secret), `CLIENT_UNVERIFIED` (discovery đúng nhưng token endpoint không trả lời rõ). Không biết được sàn đã đăng ký callback hay chưa.
- **Địa chỉ callback SSO**: hai sàn `ACTIVE` không được dùng chung. Khi server đặt `AUTH_SSO_TENANT_REDIRECT_URI` (staging và production đã đặt), mỗi sàn tự có callback trên tên miền riêng theo mã sàn, thêm sàn không phải sửa server; mục không có `code=` trong `AUTH_SSO_REDIRECT_URIS` thuộc về `AUTH_SSO_DEFAULT_TENANT`. Không đặt thì từ sàn thứ hai phải dành riêng callback trong `AUTH_SSO_REDIRECT_URIS` theo dạng `code=https://host/auth/sso/callback`, mỗi sàn một origin khác nhau. Vi phạm: kích hoạt trả `422`, đăng nhập SSO trả `409`, cấu hình trùng origin thì auth-svc không khởi động.
- `POST /auth/sso/callback` nhận thêm `iss` (tham số `iss` trên URL callback). Sai: `401`. Bắt buộc khi sàn công bố `authorization_response_iss_parameter_supported`.
- Endpoint trong discovery của sàn phải là `https` ngoài local, nếu không SSO trả `502`.
- Secret mã hóa bằng `security.Cipher` (`DATA_ENCRYPTION_KEY`), AAD: `broker.webhook_secret:<tenant_uuid>` và `broker.statement_token:<tenant_uuid>`. broker-svc đọc bảng `broker_connections`; dòng trong database thắng biến env cùng sàn.

## 6. Đội ngũ (auth-svc)

| Endpoint | Quyền | Body / Kết quả |
| :--- | :--- | :--- |
| `GET /auth/admin/me` | admin | `{id, email, name, role, all_tenants, tenant_ids}` |
| `GET /auth/admin/admins` | S | Danh sách kèm `status`, `two_factor_enabled`, `last_login_at` |
| `POST /auth/admin/admins` | S | `{email, name, role, all_tenants, tenant_ids}` → `{admin, temporary_password, totp_uri}` **một lần duy nhất** |
| `PATCH /auth/admin/admins/:id` | S | `{name?, role?, all_tenants?, tenant_ids?, status?}` |
| `POST /auth/admin/admins/:id/reset-credentials` | S | Như tạo mới; thu hồi phiên đang có |
| `POST /auth/admin/me/password` | admin | `{current_password, new_password, totp_code}` |

- `POST /auth/admin/login` và `/auth/admin/me/password`: sai 5 lần thì khóa 15 phút tính từ lần sai cuối, trả `429` kèm `Retry-After` (giây). Email không tồn tại bị đếm và khóa y hệt. Bộ đếm dùng chung giữa các server qua Redis; Redis lỗi thì từ chối đăng nhập (`500`). Cấp lại mật khẩu xóa bộ đếm đăng nhập của admin đó.
- Refresh token đã dùng mà bị gửi lại sau 10 giây: cả phiên đó bị thu hồi (user và admin). Trong 10 giây chỉ trả `401`, để hai tab làm mới cùng lúc không bị đăng xuất. Đăng xuất cũng thu hồi cả phiên.
- Không được tự hạ quyền hay tự khóa mình; luôn còn ít nhất một SUPER_ADMIN đang hoạt động.

## 7. Nhật ký, gói dịch vụ, cờ (admin-svc, prefix `/admin`)

| Endpoint | Quyền | Ghi chú |
| :--- | :--- | :--- |
| `GET /admin/audit-logs` | T | Lọc `category`, `admin_id`, `tenant_id`, `from`, `to`; kèm `admin_email`, `admin_name`, `tenant_code`. Dòng không gắn sàn chỉ S thấy |
| `GET /admin/plans` | V | `{id, tier, name, description, monthly_price_usd, revenue_share_pct, limits, features, is_public, tenant_count}` |
| `POST /admin/plans`, `PATCH /admin/plans/:id`, `DELETE /admin/plans/:id` | S | Xóa = lưu trữ; `409` khi còn sàn đang dùng |
| `GET /admin/subscriptions` | V | `{tenant_id, tenant_code, plan_id, status, cycle, custom_price_usd, started_at, current_period_start, current_period_end, trial_ends_at}` |
| `PUT /admin/subscriptions/:tenantId` | S | `{plan_id, cycle, custom_price_usd?, trial_ends_at?}`; đổi gói = đóng dòng cũ, mở dòng mới |
| `DELETE /admin/subscriptions/:tenantId` | S | Hủy gói |
| `GET /admin/usage?month=YYYY-MM` | V | Theo sàn: `members`, `trades`, `payouts`, `operators` đếm từ dữ liệu thật, kèm hạn mức của gói |
| `GET /admin/billing/overview?months=12` | S | MRR theo tháng và chia sẻ doanh thu tính từ dữ liệu thật |
| `GET /admin/invoices`, `GET /admin/invoices/:id` | V | Lọc `status`, `tenant_id`; `OVERDUE` suy ra từ `SENT` quá `due_at` |
| `POST /admin/invoices/generate` | S | `{month}`; tạo hóa đơn `DRAFT` cho mọi sàn có thời gian trả phí trong tháng, gồm cả sàn đã hủy gói sau đó (xem 7.3); chạy lại không tạo trùng |
| `POST /admin/invoices/:id/send`, `/void`, `/payments` | S | `send` đánh dấu đã phát hành và gửi email khi sàn có `billing_email`. `payments`: `{amount_usd, method, reference, note?, paid_at}`; đủ tiền → `PAID` |
| `GET /admin/feature-flags` | T | `{key, name, description, enabled, overrides: [{tenant_id, enabled}], updated_by, updated_at}` |
| `PATCH /admin/feature-flags/:key` | S | `{enabled}` |
| `PUT` / `DELETE /admin/feature-flags/:key/overrides/:tenantId` | S | `{enabled}` |

- Cờ tắt toàn cục thắng mọi ghi đè. Chỉ có cờ mà code thật sự kiểm tra: `withdrawals`, `auto_withdraw`, `ai_cashflow`, `kyc_required` (mặc định tắt) và `statement_auto_pull` (do `zentrix-broker` đọc).
- `TENANT` chỉ thấy gói công khai và gói sàn mình đang dùng. Với hóa đơn: chỉ thấy hóa đơn đã phát hành (chưa phát hành thì `404`), `recorded_by` là `null` và không có `revenue_share_check`.
- Thu tiền chỉ ghi nhận thủ công; chưa nối cổng thanh toán.

### 7.1. Hình dạng dữ liệu

Ghi thành công trả `200` kèm đối tượng mới nhất trong `data` (`POST /admin/plans` và `/payments` trả `201`; `/payments` trả lại cả hóa đơn); `DELETE` trả `200`, không có `data`. Mốc cuối kỳ (`period_end`, `current_period_end`, `to`) là **không bao gồm**. Tháng `YYYY-MM` tính theo giờ `Asia/Ho_Chi_Minh`.

| Đối tượng | Trường (ngoài các trường ở bảng trên) |
| :--- | :--- |
| Nhật ký (phân trang) | `{id, admin_id, admin_email, admin_name, action, category, tenant_id, tenant_code, target_type, target_id, old_value, new_value, ip_address, user_agent, created_at}` |
| Gói | `limits`: `{members, trades, payouts, operators}`, số nguyên hoặc `null` (không giới hạn); chỉ nhận 4 khóa này vì chỉ 4 số này đo được. `features`: mảng mã chữ hoa. `tenant_count` chỉ đếm sàn mà người gọi được xem |
| Thuê bao (không phân trang, mỗi sàn một dòng: gói đang chạy, hoặc gói cuối cùng nếu đã hủy) | thêm `id`, `plan_name`, `plan_tier`, `monthly_price_usd` (giá tháng đang áp dụng), `revenue_share_pct`, `ended_at` |
| Mức dùng (không phân trang) | `{tenant_id, tenant_code, month, period_start, period_end, plan_id, members, trades, payouts, operators, limits}`; `plan_id` và `limits` là `null` khi sàn chưa có gói |
| Hóa đơn (phân trang; chi tiết có thêm `revenue_share_check`, xem 7.3) | `{id, number, tenant_id, tenant_code, subscription_id, period_start, period_end, status, lines, total_usd, paid_usd, outstanding_usd, note, issued_at, due_at, created_at, payments}` |
| `lines[]` | `{kind: PLAN_FEE\|REVENUE_SHARE, description, amount_usd}`; `PLAN_FEE` thêm `quantity` (số tháng), `unit_amount_usd`, `period_start`, `period_end`; `REVENUE_SHARE` thêm `rate_pct`, `base_usd` |
| `payments[]` | `{id, amount_usd, method: CARD\|BANK_TRANSFER, reference, note, paid_at, recorded_by, created_at}` |
| `POST /admin/invoices/generate` | `{month, created: [hóa đơn], existing, skipped: [{tenant_id, tenant_code}]}`; `existing` là số sàn đã có hóa đơn tháng đó, `skipped` là sàn không có gì để thu |
| `GET /admin/billing/overview` | `{as_of, months: [YYYY-MM], mrr: [{month, subscription_usd, revenue_share_usd, total_usd}], segments: [{tenant_id, tenant_code, plan_id, monthly_usd, from, to}], revenue_share: [{month, tenant_id, tenant_code, rate_pct, base_usd, amount_usd}]}`; `months` 1–36, cũ nhất trước, tháng cuối là tháng hiện tại (chưa đủ tháng) |
| Cờ | `updated_by` là id admin (hoặc `null`), thêm `updated_by_email`. `overrides` chỉ gồm sàn mà người gọi được xem |

Mã `action` module này ghi: `plan.create`, `plan.update`, `plan.archive`, `subscription.set`, `subscription.cancel`, `invoice.generate`, `invoice.send`, `invoice.void`, `invoice.payment` (nhóm `BILLING`); `flag.update`, `flag.override.set`, `flag.override.delete` (nhóm `FLAG`). Ghi không làm đổi gì thì không thêm nhật ký.

### 7.2. Thuê bao **(mới)**

- `custom_price_usd` là **giá mỗi tháng** đã thỏa thuận. `PUT` thay toàn bộ: bỏ trống `custom_price_usd` = giá niêm yết, bỏ trống `trial_ends_at` = không dùng thử (đang dùng thử thì chuyển sang trả phí ngay).
- `status` được suy ra: `TRIALING` khi chưa tới `trial_ends_at`; `PAST_DUE` khi có hóa đơn `OVERDUE`; `CANCELED` khi đã hủy; còn lại `ACTIVE`. Kỳ hiện tại tự lăn theo `cycle`.
- Đổi gói, giá hoặc chu kỳ **không cắt kỳ đang chạy**: kỳ đã tính tiền giữ nguyên, điều khoản mới tính phí từ kỳ kế tiếp. Tỷ lệ chia sẻ doanh thu mới áp dụng ngay cho lệnh đóng từ lúc đổi. Không hoàn tiền theo ngày.
- `trial_ends_at` phải ở tương lai và chỉ đặt được khi sàn chưa có gói trả phí đang chạy (`422`). `PUT` không đổi gì thì không mở dòng mới.
- Hủy có hiệu lực ngay, không hoàn phí kỳ đang chạy. `404` khi sàn không có gói đang chạy.
- Mỗi dòng thuê bao **chụp lại giá tháng và tỷ lệ của gói lúc mở dòng**; `monthly_price_usd` và `revenue_share_pct` trả về là số đã chụp (hoặc giá thỏa thuận), không phải giá gói hiện tại.
- Sửa giá hoặc tỷ lệ của gói áp dụng cho sàn đang dùng **theo đúng quy tắc đổi gói ở trên**: đóng dòng đang chạy, mở dòng mới cùng `plan_id`. Phí mới tính từ kỳ kế tiếp (gói năm: từ lần gia hạn); tỷ lệ mới áp dụng cho lệnh đóng từ lúc sửa; MRR đổi từ lúc sửa. Kỳ đã qua, hóa đơn đã tạo và MRR quá khứ không đổi. Sàn có `custom_price_usd` không bị ảnh hưởng khi chỉ sửa giá.
- Dòng đã hủy có thể mang `plan_id` của gói đã lưu trữ (không nằm trong `GET /admin/plans`); dùng `plan_name` để hiển thị.

### 7.3. Cách tính hóa đơn **(mới)**

Mỗi sàn tối đa một hóa đơn (khác `VOID`) cho mỗi tháng. Chỉ tạo được cho tháng **đã kết thúc** (`422` nếu chưa), gồm cả sàn đã hủy gói sau đó.

- **Phí gói**: mỗi kỳ trả phí **bắt đầu** trong tháng là một dòng. `MONTHLY`: 1 × giá tháng. `YEARLY`: 12 × giá tháng, chỉ ở tháng kỳ năm bắt đầu; các tháng khác chỉ có chia sẻ doanh thu. Giá là `custom_price_usd` nếu có, không thì giá gói đã chụp trên dòng thuê bao. Thời gian dùng thử không tính phí.
- **Chia sẻ doanh thu** = `revenue_share_pct` × (tổng `rebate_usd` của lệnh `TRADE` cộng các dòng `CLAWBACK`, vốn âm), chỉ lấy `transactions` `PROCESSED` có `close_time` trong tháng và trong thời gian trả phí, gồm cả tài khoản chưa có chủ. Đổi tỷ lệ giữa tháng thì mỗi tỷ lệ một dòng. Clawback mang `close_time` của lệnh gốc nên trừ vào đúng tháng của lệnh đó. Tổng tháng âm thì tính `0`, không chuyển sang tháng sau.
- Mỗi dòng làm tròn tới cent (0,5 làm tròn ra xa 0). Tổng bằng 0 thì không tạo hóa đơn (`skipped`).
- Dữ liệu về **sau** khi đã tạo hóa đơn (clawback hoặc sao kê trễ) không tự sửa hóa đơn. Muốn tính lại: `void` rồi `generate` (không được nếu đã thu tiền).
- `GET /admin/invoices/:id` trả thêm `revenue_share_check`: `{billed_base_usd, current_base_usd, billed_amount_usd, current_amount_usd, mismatch}`. `billed_*` là tổng các dòng `REVENUE_SHARE` trên hóa đơn, `current_*` tính lại từ `transactions` hiện tại theo cùng công thức. `mismatch = true` nghĩa là có dữ liệu về sau khi tạo hóa đơn; hệ thống chỉ báo, không tự điều chỉnh.
- `send`: chỉ từ `DRAFT`; `due_at` = lúc phát hành + 14 ngày. `void`: từ `DRAFT`, `SENT` hoặc `OVERDUE` chưa thu đồng nào. Sai trạng thái: `409`.
- `payments`: chỉ cho hóa đơn `SENT`/`OVERDUE` (`409`), không vượt số còn thiếu (`422`), `reference` trùng trong cùng hóa đơn `409`, `paid_at` không ở tương lai. Tiền tối đa 2 số lẻ.

### 7.4. Mức dùng

`members`: thành viên có tới cuối tháng. `trades`: lệnh `TRADE` theo `close_time`. `payouts`: lệnh rút theo `requested_at`, trừ `FAILED`. `operators`: `OPERATOR` đang hoạt động có quyền trên sàn, là số **hiện tại** vì không lưu lịch sử. `month` mặc định là tháng này; tháng tương lai `400`.

### 7.5. Email (notification-svc, prefix `/admin/emails`) **(mới)**

Chỉ `SUPER_ADMIN`. Mọi thay đổi, gửi thử và gửi lại đều ghi nhật ký loại `EMAIL`. Cần migration `000027`.

| Method | Path | Ghi chú |
| --- | --- | --- |
| GET | `/templates` | `LOGIN_CODE`, `WALLET_OTP`, `PAYOUT_RECEIPT`, `MEMBER_NOTICE`, `INVOICE_ISSUED`, `ADMIN_ALERT` |
| PUT, DELETE | `/templates/:key/content` | `{subject, title, body, note}`; DELETE khôi phục mặc định |
| PUT | `/templates/:key/enabled` | `{enabled}`; `409` với loại bắt buộc (chỉ tắt được `PAYOUT_RECEIPT` và `MEMBER_NOTICE`; thông báo bảo mật vẫn được gửi khi tắt `MEMBER_NOTICE`) |
| POST | `/templates/:key/preview` | Trả `{subject, html, text}` với dữ liệu mẫu |
| POST | `/templates/:key/test` | `{recipient, content}`; tối đa 20 lần gửi thử và gửi lại mỗi giờ (`429`) |
| GET | `/logs` | Lọc `template`, `status`, `q`; giữ 90 ngày; mã luôn bị che |
| POST | `/logs/:id/resend` | `409` với email có mã, email gửi thử, email do sàn gửi |
| GET, PUT | `/settings` | `{from_name, from_email}`; để trống thì dùng mặc định của máy chủ |

Broker gọi `GET /notifications/service/templates/LOGIN_CODE` và `POST /notifications/service/logs` bằng Bearer `EMAIL_SERVICE_TOKEN`; chưa đặt biến này thì cả hai trả `404`.

## 8. AI dòng tiền (ai-svc, prefix `/ai`)

- `POST /ai/cashflow/briefing`, `POST /ai/cashflow/chat`: người dùng thường, chỉ dữ liệu của chính họ và tuyến dưới. Đường dẫn, body và kết quả theo schema có sẵn ở `zentrix-frontend/src/features/cashflow-agent`; nếu khác mục này thì frontend là chuẩn.
- Mọi con số do backend tính. Mô hình ngôn ngữ chỉ diễn giải; thiếu `ANTHROPIC_API_KEY` thì trả bản tổng hợp theo quy tắc.
- `product_analysis` trong kết quả `briefing` (chỉ F0 và F1; F2 nhận `null`) so hoa hồng của chính người xem theo sản phẩm với kỳ liền trước cùng độ dài, tính theo thời điểm ghi nhận hoa hồng:
  - `comparable = false`: lịch sử chưa phủ hết kỳ trước, nên `previous_net_usd` và `change_percent` là `null`.
  - `enough_data = false`: kỳ này dưới `min_trades` lệnh. Riêng cảnh báo giảm chỉ cần kỳ trước đủ `min_trades` lệnh.
  - `insights[].kind`: `trend` (có `direction`, `cause` là `volume` hoặc `per_lot`), `quality`, `dependency`. `volume_effect_usd` cộng `per_lot_effect_usd` bằng tổng thay đổi. `title`, `summary`, `recommendation` đã theo `locale`.

## 9. Đối soát tiền với sàn (24/12)

Nghiệp vụ: mục 4.6 của [`user-spec.md`](../business/user-spec.md).

| Endpoint | Quyền | Body / Kết quả |
| :--- | :--- | :--- |
| `GET /admin/receivables` | V | Theo sàn: chưa vào kỳ (`unsettled_usd`), kỳ đang mở, đã trả, còn thiếu, đang chờ đối soát (`held_usd`) |
| `GET /admin/settlements` | V | Danh sách kỳ, kèm các lần trả. Lọc `tenant_id`, `status` |
| `POST /wallet/settlements` | S | `{tenant_id, cutoff_date?, note?}`. **(02/01)** Bỏ trống `cutoff_date` thì gom mọi lệnh đã đóng tới lúc gọi, một ngày tạo được nhiều kỳ. Có gửi thì là ngày UTC đã kết thúc và được tính trọn. `422` khi tổng kỳ không dương |
| `POST /wallet/settlements/:id/payments` | S | `{amount_usd, reference, note?, paid_at, allow_overpaid?}`. **(31/12)** Chỉ ghi nhận, không giải ngân. `reference` được bỏ khoảng trắng và viết hoa. `409` `duplicate_reference`, `settlement_not_open`; `422` `payment_above_outstanding`, trừ khi `allow_overpaid = true`. **(01/01)** `409` `payment_from_chain` khi mã là giao dịch hệ thống đã tự đọc |
| `DELETE /wallet/settlements/:id/payments/:paymentId` | S | **(31/12)** Hủy khoản ghi nhầm khi kỳ còn mở. `404` `settlement_payment_not_found`; `409` `settlement_not_open`, `payment_from_chain` (khoản đọc từ chain không hủy được) |
| `POST /wallet/settlements/:id/release` | S | **(31/12)** `{override_reason?}`. Duyệt tiền và giải ngân, bắt buộc trừ kỳ realtime. `409` `settlement_underpaid` khi tiền trả cộng số ghi có chưa đủ, `settlement_not_open` khi đã giải ngân. **(01/01)** `409` `statement_mismatch` khi sao kê của ngày trong kỳ lệch với lệnh đã ghi (`message` có các ngày); gửi `override_reason` để vẫn duyệt, có ghi nhật ký |
| `DELETE /wallet/settlements/:id` | S | Chỉ kỳ đang mở và chưa có tiền trả |
| `GET /admin/settlement-automation` | V | **(01/01)** `{treasury, tenants}`. `treasury` là ví nhận tiền và lần đọc chain gần nhất (`checked_at`), `null` khi chưa cấu hình. Mỗi sàn: `mode`, `blocked_date` (ngày có sao kê lệch đang chặn realtime), `waiting_usd` (đã nhận, chưa dùng), `wallets` |
| `GET /admin/deposits` | V | **(01/01)** USDT treasury đã nhận. Lọc `tenant_id`, `status`: `UNKNOWN`, `WAITING`, `USED`, `IGNORED`. Khoản chưa rõ của ai chỉ hiện với admin xem được mọi sàn |
| `PUT /wallet/settlement-rules/:tenantId` | S | **(01/01)** `{mode}`: `MANUAL`, `DAILY`, `WEEKLY`, `MONTHLY`, `REALTIME`. `409` `treasury_not_configured` |
| `POST /wallet/broker-wallets` | S | **(01/01)** `{tenant_id, address, label?}`. Nhận luôn các khoản ví này đã gửi trước đó. `400` `invalid_broker_wallet`; `409` `broker_wallet_taken` |
| `DELETE /wallet/broker-wallets/:id` | S | **(01/01)** Khoản đã nhận vẫn thuộc về sàn |
| `POST /wallet/deposits/:id/ignore`, `/restore` | S | **(01/01)** `{reason}` khi bỏ qua. Chỉ với khoản chưa thuộc sàn nào. `409` `deposit_state_conflict` |
| `GET /admin/reconciliation?date=` | V | So sao kê với lệnh đã ghi: thiếu, lệch tiền, không có trong sao kê |
| `GET /admin/solvency` | S | Số dư vault so với số phải chi (`payable_usd` = Khả dụng dương + Đang xử lý) |
| `GET /admin/system` | S | Trạng thái hệ thống, chỉ xem: `commit`, `started_at`, `email_sender`, hạn mức rút (`withdrawals`), và `monitoring` đọc từ Prometheus: cảnh báo đang bật, dịch vụ, `backup_at`, `offsite_backup_at` (`null` = chưa có bản sao ngoài server). `monitoring.state` khác `OK` thì các mục đó rỗng, không có nghĩa là ổn |

**(02/01) Phí Zentrix theo lot** (mục 4.7 của [`user-spec.md`](../business/user-spec.md)). Phần đọc: xem [`admin-read-api.md`](./admin-read-api.md).

| Endpoint | Quyền | Body / Kết quả |
| :--- | :--- | :--- |
| `PUT /wallet/platform-fees/:tenantId` | S | `{symbol, usd_per_lot}`, `*` là mức mặc định, `usd_per_lot` từ 0 đến 1000, tối đa 6 số lẻ. Trả `{id, tenant_id, symbol, usd_per_lot, effective_from}`. Áp dụng cho lệnh đóng từ lúc lưu; gửi lại đúng mức đang dùng thì không đổi gì. `400` `invalid_platform_fee_rate`; `404` `tenant_not_found` |
| `DELETE /wallet/platform-fees/:tenantId?symbol=` | S | Ngừng mức đang dùng: symbol quay về mức mặc định, bỏ `*` thì không thu phí. `404` `platform_fee_rate_not_found` |
| `POST /wallet/platform-transfers` | S | `{amount, to_address, tx_hash, transferred_at, note?}`, trả `201`. Chỉ ghi lại lần chuyển đã thực hiện, server không chuyển tiền. `transferred_at` theo RFC3339, không ở tương lai. `400` `invalid_platform_transfer`; `409` `platform_balance_too_low`, `duplicate_tx_hash` |
| `POST /wallet/platform-transfers/:id/void` | S | `{reason}`. Trả tiền về số dư; mã giao dịch ghi lại được. `404` `platform_transfer_not_found`; `409` `platform_transfer_voided` |

- Giải ngân kỳ có phí ghi thêm nhật ký `platform_fee.release` (`platform_fee_usd`), tách khỏi `settlement.release` vì `OPERATOR` đọc được mục sau. Mọi nhật ký về phí không gắn sàn nên chỉ `SUPER_ADMIN` thấy.

- Ngày xử lý trước khi có `broker_statement_lines` sẽ hiện mọi lệnh là "không có trong sao kê"; cảnh báo tự bỏ qua các ngày đó.

## 10. Dữ liệu sàn bị từ chối (24/12)

| Endpoint | Quyền | Ghi chú |
| :--- | :--- | :--- |
| `GET /admin/ingest-failures` | V | Lọc `status`, `source`, `tenant_id`, `date` |
| `POST /wallet/ingest-failures/:id/retry` | T | Nguồn `WALLET` |
| `POST /brokers/ingest-failures/:id/retry` | T | Nguồn `STATEMENT`, `WEBHOOK` |
| `POST /wallet/ingest-failures/:id/ignore` | T | `{reason}`, mọi nguồn |
| `POST /brokers/:broker/submissions`, `GET /brokers/:broker/submissions` | V | Sàn gửi sao kê và xem lịch sử; chưa cộng tiền |
| `POST /brokers/submissions/:id/approve`, `/reject` | S | Duyệt thì xử lý như sao kê tải lên |

- Thu hồi về trước lệnh gốc được ghi vào đây ngay, không chặn các lệnh sau của tài khoản; khi lệnh gốc được nhận, hệ thống tự áp dụng.
- Dòng bị từ chối tự đóng khi cùng mã đó được nhận sau này. Ngày có sao kê `PARTIAL` được tự kéo lại mỗi ngày một lần, trong 7 ngày.

## 11. Thành viên, cây và ví nhận (24/12)

| Endpoint | Quyền | Ghi chú |
| :--- | :--- | :--- |
| `POST /wallet/members/:tenantId/:tenantUserId/suspend`, `/activate` | T | `{reason}`. `409` `member_is_f0`, `member_state_unchanged` |
| `GET /wallet/ledger` | M | Sổ cái của mình, kèm lý do điều chỉnh và thu hồi |
| `POST /wallet/withdrawals/:id/cancel` | M | Chỉ lệnh `PENDING_APPROVAL` của mình |
| `DELETE /wallet/payout-wallets/:id` | M | `409` `wallet_in_use` khi còn lệnh đang chạy về ví đó |

- `approve` với OPERATOR trên `OPERATOR_APPROVAL_MAX` (mặc định 500): `403` `above_operator_limit`.
- Rút tiền có thêm `422`: `payout_wallet_cooling_down` (ví mới chưa tới `usable_at`, cấu hình `PAYOUT_WALLET_COOLDOWN`, mặc định `24h`) và `kyc_required`. Đăng ký ví có thêm `422` `address_sanctioned`.

## 12. Hàng đợi chi trả (24/12)

- Payout có thêm trạng thái `QUEUED`: chưa ký, chờ tiền vault (`VAULT_FUNDS`), vault mở lại (`VAULT_PAUSED`) hoặc hạn mức ngày (`DAILY_LIMIT`). Lệnh rút vẫn là `PENDING`. Sau 72 giờ thì hoàn tiền. Admin không hoàn tay được khi còn trong hàng đợi.
- `GET /payouts/service/ledger` dành cho vault-watchdog, Bearer `PAYOUT_LEDGER_TOKEN`. **Bắt buộc cấu hình khi payout-svc dùng chung vault với broker-sim**, nếu không watchdog coi lệnh rút hợp lệ là bất thường và tạm dừng vault.

## 13. API và webhook cho đối tác (24/12, partner-svc)

- Quản lý (S), prefix `/admin/partner/:tenantId`: `/keys`, `/webhooks`, `/deliveries`. Khóa API và khóa ký chỉ trả **một lần**.
- Đối tác gọi `GET /partner/trades`, `/members`, `/commissions`, `/withdrawals` bằng `Authorization: Bearer zx_live_...`. Chỉ đọc, sàn lấy từ khóa, 120 request mỗi phút.
- Webhook ký như webhook sàn gửi vào: `X-Zentrix-Signature: sha256=hex(HMAC-SHA256(secret, timestamp + "." + body))`. Gửi lại sau 1 phút, 5 phút, 30 phút, 2 giờ, 12 giờ. `X-Zentrix-Event-Id` không đổi giữa các lần gửi, dùng để bỏ trùng. Lịch sử `/deliveries` giữ 30 ngày.
- Sự kiện: `trade.created`, `commission.settled`, `withdrawal.confirmed`, `member.linked`. Tên khác bị từ chối `422`.

## 14. KYC, hỗ trợ và cảnh báo (24/12)

- Admin (T): `/admin/kyc` (hàng chờ, hồ sơ, ảnh, `approve`, `reject`), `/admin/support/tickets` (danh sách, trả lời, đóng). Thành viên: `/kyc`, `/support/tickets`.
- `GET /admin/support/tickets` lọc được theo `status`, `category`, `tenant_id`. Yêu cầu chờ trả lời đứng trước: rút tiền và hoa hồng đầu tiên, rồi các chủ đề khác; trong mỗi nhóm, ai chờ lâu hơn đứng trên.
- Mỗi lần mở hồ sơ hoặc ảnh ghi nhật ký loại `KYC`. Dữ liệu giấy tờ không bao giờ nằm trong nhật ký. Mất `DATA_ENCRYPTION_KEY` là mất hồ sơ KYC.
- `GET /admin/notices` (V): cảnh báo đang hiệu lực. Vượt hạn mức gói và quá hạn hóa đơn **chỉ cảnh báo**, không chặn gì. Kỳ đối soát đã đủ tiền mà chưa duyệt giải ngân được nhắc ngay, chỉ với `SUPER_ADMIN`. **(01/01)** Chỉ `SUPER_ADMIN` thấy cảnh báo USDT từ ví chưa đăng ký và không đọc được chain quá 10 phút; cảnh báo realtime bị chặn vì sao kê lệch hiện với mọi admin của sàn đó.
- `POST /admin/invoices/:id/send` gửi email tới `billing_email` của sàn; kết quả có `emailed`.
