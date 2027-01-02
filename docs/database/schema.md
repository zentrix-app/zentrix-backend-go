# Zentrix – Giải thích các bảng và field

Tài liệu đi kèm [`erd.drawio`](./erd.drawio), [`user-spec.md`](../business/user-spec.md) và [`broker-data-contract.md`](../business/broker-data-contract.md).

**Quy ước chung**

- Mọi giờ lưu theo **UTC** (`TIMESTAMPTZ`).
- Tiền: `NUMERIC(20,6)` (6 chữ số thập phân). Tỷ lệ %: `NUMERIC(5,2)`, ví dụ `70.00` nghĩa là 70%.
- `Id` là `UUID`, trừ `User.Id` là số tự tăng.
- Các ví dụ dùng chung **một bộ dữ liệu** (xem mục cuối): sàn **Exness**, F0 **Minh**, F1 **Lan**, F2 **Hùng**.

---

## 1. Tenant – Sàn forex

Mỗi sàn là một "tenant". Cây đại lý, giao kèo, ví đều tách riêng theo sàn.

| Field              | Kiểu         | Ý nghĩa                                                     | Ví dụ                          |
| :----------------- | :----------- | :---------------------------------------------------------- | :----------------------------- |
| Id                 | UUID         | Mã sàn trong hệ thống                                       | `t-exness`                     |
| Code               | VARCHAR(50)  | Mã ngắn, duy nhất, dùng trong URL/config                    | `exness`                       |
| Name               | VARCHAR(200) | Tên hiển thị                                                | `Exness`                       |
| Status             | VARCHAR(24)  | `ACTIVE` / `SUSPENDED` / `DISABLED`                         | `ACTIVE`                       |
| SsoIssuer          | VARCHAR(255) | Địa chỉ SSO của sàn (OIDC issuer)                           | `https://sso.exness.com`       |
| SsoClientId        | VARCHAR(255) | Client ID sàn cấp cho Zentrix                               | `zentrix-prod`                 |
| SsoClientSecretEnc | TEXT         | Client secret đã **mã hóa** (không bao giờ lưu bản rõ)      | `v1:Q2l3Zk…`                   |
| SessionsRevokedAt  | TIMESTAMPTZ  | Refresh token của thành viên phát hành tới giây này bị từ chối; ghi khi đổi issuer hoặc client id | `null` |
| CreatedAt          | TIMESTAMPTZ  | Lúc tạo                                                     | `2026-10-01 00:00`             |

---

## 2. User – Người dùng

Một người đăng nhập qua SSO của một sàn. Không có mật khẩu.

| Field         | Kiểu         | Ý nghĩa                                                        | Ví dụ                 |
| :------------ | :----------- | :------------------------------------------------------------- | :-------------------- |
| Id            | BIGINT       | Mã người dùng                                                  | `1003`                |
| Name          | VARCHAR(200) | Họ tên (lấy từ SSO)                                            | `Trần Văn Hùng`       |
| Email         | VARCHAR(255) | Email (lấy từ SSO), dùng để gửi OTP                            | `hung@gmail.com`      |
| EmailVerified | BOOLEAN      | Sàn đã xác minh email chưa. `false` thì **không gửi OTP**      | `true`                |
| Status        | VARCHAR(24)  | `ACTIVE` / `LOCKED` / `DISABLED`                               | `ACTIVE`              |
| LastLoginAt   | TIMESTAMPTZ  | Lần đăng nhập gần nhất                                         | `2026-10-24 08:15`    |
| CreatedAt     | TIMESTAMPTZ  | Lần đầu đăng nhập (tài khoản được tạo)                         | `2026-10-02 09:00`    |

---

## 3. Admin – Quản trị viên

Người vận hành Zentrix. Đăng nhập riêng (email + mật khẩu + 2FA), **không** qua SSO của sàn. Dùng để quản lý sàn và xử lý lệnh rút cần duyệt tay.

| Field         | Kiểu         | Ý nghĩa                                  | Ví dụ                 |
| :------------ | :----------- | :--------------------------------------- | :-------------------- |
| Id            | UUID         | Mã admin                                 | `adm-01`              |
| Email         | VARCHAR(255) | Email đăng nhập                          | `ops@zentrix.io`      |
| PasswordHash  | VARCHAR(255) | Mật khẩu đã băm (bcrypt)                 | `$2a$10$Xk…`          |
| TotpSecretEnc | TEXT         | Khóa 2FA (Google Authenticator), đã mã hóa | `v1:a9Fz…`          |
| Role          | VARCHAR(24)  | `SUPER_ADMIN` / `OPERATOR` / `TENANT` (tài khoản của sàn, chỉ xem, luôn giới hạn theo sàn) | `OPERATOR` |
| Status        | VARCHAR(24)  | `ACTIVE` / `DISABLED`                    | `ACTIVE`              |
| LastLoginAt   | TIMESTAMPTZ  | Lần đăng nhập gần nhất                   | `2026-10-24 07:00`    |
| Name          | VARCHAR(120) | Tên hiển thị (trống với admin cũ)        | `Nguyễn Vận Hành`     |
| AllTenants    | BOOLEAN      | OPERATOR được xem mọi sàn. Admin có trước migration `000007` là `true`, admin mới mặc định `false` | `false` |
| SessionsRevokedAt | TIMESTAMPTZ | Mốc thu hồi phiên gần nhất, trống nếu chưa từng thu hồi | `null` |

- `SUPER_ADMIN` luôn có quyền trên mọi sàn, không phụ thuộc `AllTenants`. Quyền đọc từ database ở mỗi request.
- Cấp lại mật khẩu/2FA, tự đổi mật khẩu hoặc khóa admin sẽ ghi `SessionsRevokedAt` trong cùng transaction. Mọi token admin phát hành trong hoặc trước giây đó bị từ chối ở mọi module, kể cả làm mới token.

### 3b. AdminTenantScope – Sàn được giao cho OPERATOR

| Field    | Kiểu | Ý nghĩa                                   | Ví dụ      |
| :------- | :--- | :---------------------------------------- | :--------- |
| AdminId  | UUID | Admin (khóa chính cùng `TenantId`)        | `adm-01`   |
| TenantId | UUID | Sàn được giao                             | `t-exness` |

Chỉ dùng khi `AllTenants = false`; bật `AllTenants` thì các dòng này bị xóa.

---

## 4. TenantUser – Vị trí của user trong cây đại lý của một sàn

Bảng trung tâm. Một dòng = một người trên một sàn, cho biết người đó là F0/F1/F2 và đứng dưới ai.

| Field              | Kiểu         | Ý nghĩa                                                                                       | Ví dụ (Hùng)        |
| :----------------- | :----------- | :-------------------------------------------------------------------------------------------- | :------------------ |
| Id                 | UUID         | Mã thành viên                                                                                 | `tu-hung`           |
| TenantId           | UUID         | Thuộc sàn nào                                                                                 | `t-exness`          |
| UserId             | BIGINT       | Là người dùng nào                                                                             | `1003`              |
| ExternalUserUuid   | VARCHAR(100) | Mã của user **bên sàn** (`sub` trong SSO). Dùng để nhận diện khi đăng nhập. Duy nhất trong 1 sàn | `exn-8f3a21`     |
| DisplayName        | VARCHAR(200) | Tên do SSO của **chính sàn này** cung cấp. `users.name` dùng chung giữa các sàn, không hiển thị cho sàn khác | `Trần Văn Hùng` |
| Role               | VARCHAR(4)   | `F0` / `F1` / `F2`                                                                            | `F2`                |
| ReferralCode       | VARCHAR(20)  | **(26/12) Không còn dùng.** Giữ lại để deploy an toàn, không code nào đọc hay ghi              | `null`              |
| ParentTenantUserId | UUID         | Tuyến trên trực tiếp. F1 trỏ tới F0. F2 trỏ tới F1, hoặc tới F0 khi không có đại lý. F0 và F2 chưa thuộc ai để trống | `tu-lan`            |
| LinkedAt           | TIMESTAMPTZ  | **(26/12)** Vị trí hiện tại bắt đầu từ lúc nào theo sàn. Chỉ lệnh **đóng từ** mốc này mới chia cho tuyến này. F2 chưa liên kết để trống | `2026-10-05 10:00`  |
| Status             | VARCHAR(24)  | `ACTIVE` / `SUSPENDED` / `DISABLED`                                                           | `ACTIVE`            |
| CreatedAt          | TIMESTAMPTZ  | Lúc tạo                                                                                       | `2026-10-05 09:50`  |

> **(28/10/2026)** Lần đầu đăng nhập SSO, hệ thống tạo dòng ở trạng thái **chưa liên kết** (`Role = F2`, `ParentTenantUserId` trống). **(26/12)** Khách sàn đã báo tuyến mà chưa từng đăng nhập cũng có dòng này; `users.email` của họ là `client.<Id>@unclaimed.invalid` cho đến lần đăng nhập đầu tiên, và không email nào được gửi tới đó. Vị trí trong cây chỉ đổi theo `broker_clients` (mục 13b). **(30/12)** Một sàn có nhiều F0.

**Cả cây trong ví dụ:**

| Id        | Người | Role | ParentTenantUserId | LinkedAt           |
| :-------- | :---- | :--- | :----------------- | :----------------- |
| `tu-minh` | Minh  | F0   | `null`             | `2026-10-01 09:00` |
| `tu-lan`  | Lan   | F1   | `tu-minh`          | `2026-10-03 14:00` |
| `tu-hung` | Hùng  | F2   | `tu-lan`           | `2026-10-05 10:00` |

---

## 5. TradingAccount – Tài khoản giao dịch MT4/MT5

Một trader có thể có nhiều tài khoản trên cùng một sàn. Hoa hồng của mọi tài khoản đều tính cho trader đó.

| Field         | Kiểu        | Ý nghĩa                                                    | Ví dụ              |
| :------------ | :---------- | :--------------------------------------------------------- | :----------------- |
| Id            | UUID        | Mã tài khoản trong hệ thống                                | `ta-hung-1`        |
| TenantId      | UUID        | Thuộc sàn nào                                              | `t-exness`         |
| TenantUserId  | UUID        | Của ai. **Trống** khi khách chưa có membership trên Zentrix (lệnh của tài khoản này chờ) | `tu-hung` |
| ExternalClientId | VARCHAR(100) | **(mới)** `client_id` của sàn (= `sub` SSO). Khách đăng nhập sau thì tài khoản tự gán vào membership | `exn-8f3a21` |
| AccountNumber | VARCHAR(50) | Số tài khoản MT (login). Duy nhất trong 1 sàn              | `51234567`         |
| Platform      | VARCHAR(8)  | `MT4` / `MT5`. **Trống** khi tài khoản được tạo từ một lệnh trước khi sàn mô tả nó | `MT5` |
| AccountType   | VARCHAR(16) | `STANDARD` / `CENT`                                        | `STANDARD`         |
| Currency      | VARCHAR(8)  | `USD` / `USC` (tài khoản cent)                             | `USD`              |
| Status        | VARCHAR(24) | `ACTIVE` / `ARCHIVED`                                      | `ACTIVE`           |
| CreatedAt     | TIMESTAMPTZ | Lúc thêm vào hệ thống                                      | `2026-10-05 10:05` |

---

## 6. CommissionAgreement – Giao kèo % (có lịch sử)

Mỗi lần đổi % là **thêm dòng mới**, dòng cũ được đóng lại bằng `EffectiveTo`. Nhờ vậy luôn tra được % tại bất kỳ thời điểm nào.

- **R1** (F0 → F1): `ParentTenantUserId` = F0, `ChildTenantUserId` = F1 cụ thể.
- **R2** (F1 → F2): `ParentTenantUserId` = F1, `ChildTenantUserId` = **để trống** (áp dụng cho mọi F2 của F1).

| Field              | Kiểu         | Ý nghĩa                                                    | Ví dụ (R1)          |
| :----------------- | :----------- | :--------------------------------------------------------- | :------------------ |
| Id                 | UUID         | Mã giao kèo                                                | `ag-r1-1`           |
| TenantId           | UUID         | Áp dụng ở sàn nào                                          | `t-exness`          |
| ParentTenantUserId | UUID         | Người đặt %                                                | `tu-minh`           |
| ChildTenantUserId  | UUID         | Người được nhận %. Trống = mọi F2 của Parent               | `tu-lan`            |
| Rate               | NUMERIC(5,2) | Tỷ lệ %, từ 0.00 đến 100.00                                | `70.00`             |
| EffectiveFrom      | TIMESTAMPTZ  | Bắt đầu áp dụng (tính cả mốc này)                          | `2026-10-03 14:00`  |
| EffectiveTo        | TIMESTAMPTZ  | Hết áp dụng (không tính mốc này). Trống = đang áp dụng     | `null`              |
| CreatedBy          | UUID         | Ai đặt / đổi                                               | `tu-minh`           |
| CreatedAt          | TIMESTAMPTZ  | Lúc lưu                                                    | `2026-10-03 14:00`  |

**Ví dụ lịch sử R2 của Lan** (đổi từ 40% lên 50% lúc 20/10 10:00):

| Id        | Parent   | Child  | Rate    | EffectiveFrom      | EffectiveTo        |
| :-------- | :------- | :----- | :------ | :----------------- | :----------------- |
| `ag-r2-1` | `tu-lan` | `null` | `40.00` | `2026-10-03 14:30` | `2026-10-20 10:00` |
| `ag-r2-2` | `tu-lan` | `null` | `50.00` | `2026-10-20 10:00` | `null`             |

Lệnh đóng lúc `2026-10-15` → tra ra `ag-r2-1` (40%). Lệnh đóng lúc `2026-10-21` → `ag-r2-2` (50%).

---

## 7. Transaction – Lệnh đã đóng (dữ liệu sàn gửi về)

Mỗi dòng là một lệnh đã đóng mà sàn trả hoa hồng, hoặc một lần sàn **thu hồi** hoa hồng.

| Field                 | Kiểu          | Ý nghĩa                                                                            | Ví dụ (lệnh)        | Ví dụ (thu hồi)     |
| :-------------------- | :------------ | :--------------------------------------------------------------------------------- | :------------------ | :------------------ |
| Id                    | UUID          | Mã trong hệ thống                                                                  | `tx-001`            | `tx-002`            |
| TenantId              | UUID          | Sàn                                                                                | `t-exness`          | `t-exness`          |
| TenantUserId          | UUID          | Trader đặt lệnh. **Trống** khi lúc nhận lệnh tài khoản chưa có chủ; về sau lệnh tính cho chủ của tài khoản (`pkg/core/tradesql`) | `tu-hung`           | `tu-hung`           |
| TradingAccountId      | UUID          | Tài khoản MT đặt lệnh                                                              | `ta-hung-1`         | `ta-hung-1`         |
| ExternalTransactionId | VARCHAR(120)  | Mã của sàn (ticket). Duy nhất trong 1 sàn, chống nhận trùng                        | `88812345`          | `CB-88812345`       |
| Type                  | VARCHAR(16)   | `TRADE` (lệnh) / `CLAWBACK` (sàn thu hồi)                                          | `TRADE`             | `CLAWBACK`          |
| OriginalTransactionId | UUID          | Với `CLAWBACK`: thu hồi của lệnh nào                                               | `null`              | `tx-001`            |
| Symbol                | VARCHAR(20)   | Cặp tiền / sản phẩm                                                                | `XAUUSD`            | `XAUUSD`            |
| Lots                  | NUMERIC(12,2) | Khối lượng (lot)                                                                   | `125.00`            | `0.00`              |
| OpenTime              | TIMESTAMPTZ   | Giờ mở lệnh (chỉ để tham khảo)                                                     | `2026-10-10 08:00`  | `null`              |
| CloseTime             | TIMESTAMPTZ   | **Giờ đóng lệnh – mốc để tra %**                                                   | `2026-10-10 09:00`  | `2026-10-10 09:00`  |
| RebateAmount          | NUMERIC(20,6) | Hoa hồng sàn báo, theo đơn vị gốc. Thu hồi ghi số âm                               | `1000.000000`       | `-200.000000`       |
| RebateCurrency        | VARCHAR(8)    | `USD` / `USC`                                                                      | `USD`               | `USD`               |
| RebateUsd             | NUMERIC(20,6) | Hoa hồng quy ra USD = **P** (USC thì chia 100)                                     | `1000.000000`       | `-200.000000`       |
| Status                | VARCHAR(16)   | `PENDING` (**(30/12)** chờ sàn xếp nhánh, chưa ai được ghi tiền) / `PROCESSED` (đã chia) / `FAILED` | `PROCESSED`         | `PROCESSED`         |
| ReceivedAt            | TIMESTAMPTZ   | Lúc sàn gửi dữ liệu về (**không** dùng để tra %)                                   | `2026-10-10 15:00`  | `2026-10-22 11:00`  |
| F0TenantUserId        | UUID          | **(30/12)** F0 của lệnh lúc chia. Trống khi còn `PENDING`                         | `tu-minh`           | `tu-minh`           |

> Với `CLAWBACK`, `CloseTime` lấy theo lệnh gốc để tra đúng % lúc đầu.
> Tài khoản cent: `RebateAmount = 100000`, `RebateCurrency = USC` → `RebateUsd = 1000`.

---

## 8. CommissionTransaction – Hoa hồng của từng người

Mỗi `Transaction` sinh ra **tối đa 3 dòng**: một cho F0, một cho F1, một cho F2. Lưu lại `R1Used`/`R2Used` để sau này thu hồi đúng % gốc, kể cả khi giao kèo đã đổi.

| Field                   | Kiểu          | Ý nghĩa                                                                 | Ví dụ (dòng của Hùng) |
| :---------------------- | :------------ | :---------------------------------------------------------------------- | :-------------------- |
| Id                      | UUID          | Mã dòng hoa hồng                                                        | `ct-003`              |
| TenantId                | UUID          | Sàn                                                                     | `t-exness`            |
| TransactionId           | UUID          | Từ lệnh nào                                                             | `tx-001`              |
| BeneficiaryTenantUserId | UUID          | Ai nhận                                                                 | `tu-hung`             |
| Role                    | VARCHAR(4)    | Người nhận ở vai trò nào trong lệnh này                                 | `F2`                  |
| R1AgreementId           | UUID          | Giao kèo R1 đã dùng                                                     | `ag-r1-1`             |
| R2AgreementId           | UUID          | Giao kèo R2 đã dùng. Trống nếu không có F2 (F1 tự giao dịch)            | `ag-r2-1`             |
| R1Used                  | NUMERIC(5,2)  | % R1 tại giờ đóng lệnh                                                  | `70.00`               |
| R2Used                  | NUMERIC(5,2)  | % R2 tại giờ đóng lệnh                                                  | `40.00`               |
| BaseAmount              | NUMERIC(20,6) | P – hoa hồng sàn trả cho lệnh                                           | `1000.000000`         |
| CommissionAmount        | NUMERIC(20,6) | Số tiền người này nhận. Thu hồi ghi số âm                               | `280.000000`          |
| Currency                | VARCHAR(8)    | Luôn `USD`                                                              | `USD`                 |
| Status                  | VARCHAR(16)   | `POSTED` (đã cộng vào ví) / `REVERSED` (đã bị thu hồi toàn bộ)          | `POSTED`              |
| ReversalOfId            | UUID          | Với dòng thu hồi: thu hồi của dòng nào                                  | `null`                |
| CreatedAt               | TIMESTAMPTZ   | Lúc tính                                                                | `2026-10-10 15:00`    |

**Lệnh `tx-001` (P = 1,000, R1 = 70%, R2 = 40%) sinh ra:**

| Id       | Người nhận | Role | CommissionAmount |
| :------- | :--------- | :--- | :--------------- |
| `ct-001` | `tu-minh`  | F0   | `300.000000`     |
| `ct-002` | `tu-lan`   | F1   | `420.000000`     |
| `ct-003` | `tu-hung`  | F2   | `280.000000`     |

**Sàn thu hồi 200 (`tx-002`) sinh ra:**

| Id       | Người nhận | Role | CommissionAmount | ReversalOfId |
| :------- | :--------- | :--- | :--------------- | :----------- |
| `ct-004` | `tu-minh`  | F0   | `-60.000000`     | `ct-001`     |
| `ct-005` | `tu-lan`   | F1   | `-84.000000`     | `ct-002`     |
| `ct-006` | `tu-hung`  | F2   | `-56.000000`     | `ct-003`     |

---

## 9. WalletAccount – Ví nội bộ (số dư)

Mỗi người trên mỗi sàn có một ví USD.

| Field            | Kiểu          | Ý nghĩa                                                                 | Ví dụ (Lan, cuối ví dụ) |
| :--------------- | :------------ | :---------------------------------------------------------------------- | :---------------------- |
| Id               | UUID          | Mã ví                                                                   | `wa-lan`                |
| TenantId         | UUID          | Sàn                                                                     | `t-exness`              |
| TenantUserId     | UUID          | Của ai                                                                  | `tu-lan`                |
| Currency         | VARCHAR(8)    | Luôn `USD`                                                              | `USD`                   |
| HeldBalance      | NUMERIC(20,6) | **Chờ đối soát** – bằng tổng `CommissionTransaction` có `Held = true`, không bao giờ âm | `0.000000`  |
| AvailableBalance | NUMERIC(20,6) | **Khả dụng** – rút được. **Có thể âm** khi bị thu hồi sau khi đã rút    | `-64.000000`            |
| PendingBalance   | NUMERIC(20,6) | **Đang xử lý** – đang nằm trong lệnh rút chưa xong                      | `0.000000`              |
| TotalWithdrawn   | NUMERIC(20,6) | **Đã rút** – tổng đã rút thành công từ trước đến nay                    | `400.000000`            |
| RowVersion       | BIGINT        | Tăng 1 mỗi lần cập nhật, chống 2 thao tác ghi đè nhau                   | `5`                     |
| Status           | VARCHAR(16)   | `ACTIVE` / `FROZEN` (khóa ví)                                           | `ACTIVE`                |
| FrozenReason     | VARCHAR(500)  | **(mới)** Lý do khóa, chỉ Admin thấy. Mở khóa thì xóa cả 3 cột          | `null`                  |
| FrozenAt         | TIMESTAMPTZ   | **(mới)** Lúc khóa                                                      | `null`                  |
| FrozenBy         | UUID          | **(mới)** Admin khóa                                                    | `null`                  |

---

## 10. WalletLedger – Sổ cái (lịch sử thay đổi số dư)

Mỗi lần số dư thay đổi là **một dòng**, không bao giờ sửa hay xóa. Cộng dồn sổ cái phải ra đúng số dư trong `WalletAccount`.

| Field           | Kiểu          | Ý nghĩa                                                                                                              | Ví dụ              |
| :-------------- | :------------ | :------------------------------------------------------------------------------------------------------------------- | :----------------- |
| Id              | UUID          | Mã dòng                                                                                                              | `wl-lan-1`         |
| TenantId        | UUID          | Sàn                                                                                                                  | `t-exness`         |
| WalletAccountId | UUID          | Ví nào                                                                                                               | `wa-lan`           |
| Type            | VARCHAR(24)   | `COMMISSION` / `COMMISSION_RELEASE` / `CLAWBACK` / `WITHDRAW_HOLD` / `WITHDRAW_SUCCESS` / `WITHDRAW_REFUND` / `ADJUSTMENT`                  | `COMMISSION`       |
| Amount          | NUMERIC(20,6) | Số tiền thay đổi (luôn dương; tăng hay giảm xem cột trước/sau)                                                       | `420.000000`       |
| AvailableBefore | NUMERIC(20,6) | Khả dụng trước                                                                                                       | `0.000000`         |
| AvailableAfter  | NUMERIC(20,6) | Khả dụng sau                                                                                                         | `420.000000`       |
| HeldBefore, HeldAfter | NUMERIC(20,6) | Chờ đối soát trước và sau; dòng trước migration `000034` là 0 | `0.000000` |
| PendingBefore   | NUMERIC(20,6) | Đang xử lý trước                                                                                                     | `0.000000`         |
| PendingAfter    | NUMERIC(20,6) | Đang xử lý sau                                                                                                       | `0.000000`         |
| ReferenceType   | VARCHAR(32)   | Nguồn gốc: `COMMISSION_TRANSACTION` / `WITHDRAWAL` / `ADMIN`                                                         | `COMMISSION_TRANSACTION` |
| ReferenceId     | UUID          | Mã bản ghi nguồn                                                                                                     | `ct-002`           |
| CreatedAt       | TIMESTAMPTZ   | Lúc ghi                                                                                                              | `2026-10-10 15:00` |

**Sổ cái của Lan trong ví dụ:**

| #   | Type             | Amount | Khả dụng       | Đang xử lý   | Nguồn      |
| :-- | :--------------- | :----- | :------------- | :----------- | :--------- |
| 1   | COMMISSION       | 420    | 0 → 420        | 0 → 0        | `ct-002`   |
| 2   | WITHDRAW_HOLD    | 400    | 420 → 20       | 0 → 400      | `wd-001`   |
| 3   | WITHDRAW_SUCCESS | 400    | 20 → 20        | 400 → 0      | `wd-001`   |
| 4   | CLAWBACK         | 84     | 20 → **−64**   | 0 → 0        | `ct-005`   |

Sau dòng 3, `TotalWithdrawn` tăng từ 0 lên 400. Sau dòng 4, Lan **không rút được** cho tới khi có thêm ít nhất 64 USD hoa hồng.

**(mới)** Dòng `ADJUSTMENT` có `ReferenceType` = `ADMIN` và `ReferenceId` = `wallet_adjustments.id`.

### 10b. WalletAdjustment – Điều chỉnh số dư bởi Admin (mới)

| Field           | Kiểu          | Ý nghĩa                                                             |
| :-------------- | :------------ | :------------------------------------------------------------------ |
| Id              | UUID          | Mã điều chỉnh                                                       |
| TenantId, TenantUserId, WalletAccountId | UUID | Ví được điều chỉnh                                   |
| Amount          | NUMERIC(20,6) | Có dấu, khác 0. Số trừ không được làm Khả dụng âm                   |
| Reason          | VARCHAR(500)  | Bắt buộc                                                            |
| IdempotencyKey  | VARCHAR(64)   | Duy nhất trong một sàn. Gửi lại cùng mã → không điều chỉnh lần nữa  |
| CreatedBy, CreatedAt | UUID, TIMESTAMPTZ | Admin (`SUPER_ADMIN`) và thời điểm                         |

---

## 11. UserWallet – Ví crypto nhận tiền

Địa chỉ ví BEP-20 mà user rút tiền về. Phải xác thực OTP mới dùng được.

| Field         | Kiểu         | Ý nghĩa                                                          | Ví dụ                                          |
| :------------ | :----------- | :--------------------------------------------------------------- | :--------------------------------------------- |
| Id            | UUID         | Mã ví                                                            | `uw-lan`                                       |
| TenantId      | UUID         | Sàn                                                              | `t-exness`                                     |
| TenantUserId  | UUID         | Của ai                                                           | `tu-lan`                                       |
| Network       | VARCHAR(16)  | Mạng. Hiện chỉ có `BEP20`                                        | `BEP20`                                        |
| WalletAddress | VARCHAR(42)  | Địa chỉ `0x` + 40 ký tự hex, lưu **chữ thường**                  | `0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed`   |
| Status        | VARCHAR(16)  | `PENDING_OTP` (chờ OTP) / `ACTIVE` (dùng được) / `DISABLED`      | `ACTIVE`                                       |
| VerifiedAt    | TIMESTAMPTZ  | Lúc nhập đúng OTP                                                | `2026-10-11 09:03`                             |
| IsDefault     | BOOLEAN      | Ví mặc định khi rút                                              | `true`                                         |
| CreatedAt     | TIMESTAMPTZ  | Lúc nhập địa chỉ                                                 | `2026-10-11 09:00`                             |

---

## 12. WalletOtp – Mã OTP xác thực ví

Mỗi lần gửi OTP là một dòng. Chỉ lưu **mã đã băm**, không lưu mã gốc.

| Field          | Kiểu        | Ý nghĩa                                                  | Ví dụ              |
| :------------- | :---------- | :------------------------------------------------------- | :----------------- |
| Id             | UUID        | Mã lần gửi                                               | `otp-01`           |
| UserWalletId   | UUID        | Xác thực cho ví nào                                      | `uw-lan`           |
| OtpHash        | VARCHAR(255)| Mã OTP đã băm                                            | `$2a$10$Lq…`       |
| ExpiresAt      | TIMESTAMPTZ | Hết hạn = lúc gửi + **15 phút**                          | `2026-10-11 09:15` |
| FailedAttempts | INT         | Số lần nhập sai. Tới **5** thì hủy mã                    | `0`                |
| UsedAt         | TIMESTAMPTZ | Lúc dùng thành công. Trống = chưa dùng                   | `2026-10-11 09:03` |
| CreatedAt      | TIMESTAMPTZ | Lúc gửi                                                  | `2026-10-11 09:00` |

- **(mới)** Giới hạn tính trên mọi mã của cùng `TenantUserId` theo `CreatedAt`: cách nhau 1 phút, 10 mã và 10 lần sai trong 24 giờ. Đếm khi đang khóa các ví của user nên yêu cầu song song không vượt được.
- **(mới)** Xin mã lại cho ví đang `ACTIVE` không đổi trạng thái ví.

---

## 13. Withdrawals – Lệnh rút tiền

| Field           | Kiểu          | Ý nghĩa                                                                                  | Ví dụ                                        |
| :-------------- | :------------ | :--------------------------------------------------------------------------------------- | :------------------------------------------- |
| Id              | UUID          | Mã lệnh rút                                                                              | `wd-001`                                     |
| TenantId        | UUID          | Sàn                                                                                      | `t-exness`                                   |
| TenantUserId    | UUID          | Ai rút                                                                                   | `tu-lan`                                     |
| WalletAccountId | UUID          | Rút từ ví nội bộ nào                                                                     | `wa-lan`                                     |
| UserWalletId    | UUID          | Rút về ví crypto nào                                                                     | `uw-lan`                                     |
| Amount          | NUMERIC(20,6) | Số tiền rút (W), tối thiểu 10                                                            | `400.000000`                                 |
| Fee             | NUMERIC(20,6) | Phí cố định                                                                              | `0.200000`                                   |
| ReceiveAmount   | NUMERIC(20,6) | Thực nhận = Amount − Fee                                                                 | `399.800000`                                 |
| Network         | VARCHAR(16)   | Mạng                                                                                     | `BEP20`                                      |
| WalletAddress   | VARCHAR(42)   | Địa chỉ nhận, **chụp lại tại lúc rút** (đổi ví sau này không ảnh hưởng lệnh cũ)          | `0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed` |
| Status          | VARCHAR(16)   | `PENDING` → `BROADCAST` → `CONFIRMED`, hoặc `FAILED` / `NEEDS_REVIEW`. **(mới)** Lệnh lớn bắt đầu ở `PENDING_APPROVAL`: đã giữ tiền, chưa gửi payout-svc | `CONFIRMED` |
| TxHash          | VARCHAR(66)   | Mã giao dịch trên BscScan, có khi đã gửi lên chain                                       | `0x9c1f…e2a4`                                |
| IdempotencyKey  | VARCHAR(64)   | Mã app gửi kèm mỗi lần bấm rút. Bấm 2 lần cùng mã → chỉ tạo 1 lệnh                       | `b7d2c9e0-…`                                 |
| RequestedAt     | TIMESTAMPTZ   | Lúc tạo lệnh                                                                             | `2026-10-12 10:00`                           |
| BroadcastAt     | TIMESTAMPTZ   | Lúc gửi lên chain                                                                        | `2026-10-12 10:01`                           |
| ConfirmedBlock  | BIGINT        | Block chứa giao dịch. Đủ 15 block sau đó thì `CONFIRMED`                                 | `43128765`                                   |
| CompletedAt     | TIMESTAMPTZ   | Lúc kết thúc (thành công hoặc thất bại)                                                  | `2026-10-12 10:02`                           |
| FailureReason   | VARCHAR(500)  | Lý do thất bại                                                                           | `null`                                       |
| ReviewedBy      | UUID          | Admin xử lý tay (khi `NEEDS_REVIEW`), hoặc **(mới)** từ chối lệnh chờ duyệt              | `null`                                       |
| ApprovedBy      | UUID          | **(mới)** Admin duyệt lệnh `PENDING_APPROVAL`                                            | `null`                                       |
| ApprovedAt      | TIMESTAMPTZ   | **(mới)** Lúc duyệt                                                                      | `null`                                       |
| Source          | VARCHAR(8)    | **(mới)** `MANUAL` (user bấm) / `AUTO` (hệ thống tự rút)                                 | `MANUAL`                                     |

### AutoWithdrawConfig – Cài đặt tự động rút (mới)

| Field         | Kiểu          | Ý nghĩa                                                                                   |
| :------------ | :------------ | :---------------------------------------------------------------------------------------- |
| TenantId, TenantUserId | UUID | Khóa chính                                                                                |
| Enabled       | BOOLEAN       | User bật hay tắt                                                                          |
| Threshold     | NUMERIC(20,6) | Khả dụng đạt mức này thì tự rút                                                           |
| UserWalletId  | UUID          | Ví nhận tiền                                                                              |
| LastAttemptAt | TIMESTAMPTZ   | Lần chạy gần nhất. Mỗi ngày (UTC) một lần                                                 |
| LastError     | VARCHAR(500)  | Lý do thất bại của lần đó, `null` nếu đã tạo lệnh. Lưu lại cài đặt thì xóa và được thử lại |

Lệnh tự động dùng `IdempotencyKey` = `auto:<tenant_user_id>:<YYYYMMDD>`, nên nhiều server chạy cùng lúc cũng chỉ tạo một lệnh. App không được gửi mã bắt đầu bằng `auto:`.

---

## 13b. BrokerClient – Thông tin khách do sàn báo (mới)

Từ `CLIENT_UPSERT` và `clients` của sao kê. **(26/12) Nguồn duy nhất của cây F0/F1/F2**: broker-svc ghi, wallet-svc áp dụng các dòng `TierPending` trước khi chia lệnh và khi nhận sự kiện `broker.tree-events`.

| Field            | Kiểu         | Ý nghĩa                                         | Ví dụ              |
| :--------------- | :----------- | :---------------------------------------------- | :----------------- |
| TenantId         | UUID         | Sàn (khóa chính cùng `ExternalClientId`)        | `t-exness`         |
| ExternalClientId | VARCHAR(100) | `client_id` của sàn                             | `exn-minh`         |
| IsPartner        | BOOLEAN      | Sàn báo là partner/IB                           | `true`             |
| PartnerCode      | VARCHAR(100) | Mã partner bên sàn                              | `P-12345`          |
| ReportedAt       | TIMESTAMPTZ  | Thời điểm của báo cáo; báo cáo cũ không ghi đè báo cáo mới | `2026-10-22 00:00` |
| DisplayName      | VARCHAR(200) | Tên sàn gửi, dùng đến khi khách đăng nhập       | `Minh`             |
| Tier             | VARCHAR(4)   | `F0` / `F1` / `F2`. Trống: sàn chưa nói gì về vị trí | `F1`          |
| ParentClientId   | VARCHAR(100) | `client_id` của tuyến trên                      | `exn-minh`         |
| TierSince        | TIMESTAMPTZ  | Vị trí có hiệu lực từ lúc nào                   | `2026-12-26 09:00` |
| TierReportedAt   | TIMESTAMPTZ  | Thứ hạng của báo cáo tuyến: mốc muộn hơn giữa giờ báo cáo và `tier_since` được gửi kèm | `2026-12-26 09:00` |
| TierPending      | BOOLEAN      | Có thay đổi chưa áp dụng vào cây                | `false`            |
| TierProblem      | VARCHAR(40)  | Vì sao chưa áp dụng được: `parent_unknown`, `parent_not_f1`, `parent_not_f0`, `has_agents` | `null` |

Migration `000054`; nhiều F0 cần `000057`. Thứ tự deploy: migration, server, rồi broker-svc.

## 13c. BrokerStatement – Sao kê ngày đã nhận (mới)

| Field         | Kiểu        | Ý nghĩa                                             | Ví dụ        |
| :------------ | :---------- | :-------------------------------------------------- | :----------- |
| Id            | UUID        | Mã lần nhận                                         | `bs-001`     |
| TenantId      | UUID        | Sàn                                                 | `t-exness`   |
| StatementDate | DATE        | Ngày sao kê                                         | `2026-10-22` |
| Source        | VARCHAR(16) | `PULL` (Zentrix kéo) / `UPLOAD` (Admin tải lên)     | `PULL`       |
| Status        | VARCHAR(16) | `PROCESSED` / `PARTIAL` (có dòng lỗi) / `FAILED` (totals lệch hoặc không tải được) | `PROCESSED` |
| LinesTotal / LinesAccepted / LinesRejected | INT | Số dòng | `3 / 3 / 0` |
| Error         | TEXT        | Lý do khi `FAILED`                                  | `null`       |
| ReceivedAt    | TIMESTAMPTZ | Lúc nhận                                            | `2026-10-23 02:00` |


### BrokerConnection – Kết nối với sàn

Mỗi sàn tối đa một dòng, sửa qua `/auth/admin/tenants/:id/connection`; broker-svc đọc và ưu tiên hơn biến env cùng sàn.

| Field             | Kiểu         | Ý nghĩa                                                                 | Ví dụ                         |
| :---------------- | :----------- | :---------------------------------------------------------------------- | :---------------------------- |
| TenantId          | UUID         | Sàn (khóa chính)                                                        | `t-exness`                    |
| WebhookSecretEnc  | TEXT         | Secret ký webhook, đã mã hóa (AAD `broker.webhook_secret:<tenant_uuid>`) | `v1:Zk3…`                    |
| StatementUrl      | VARCHAR(500) | Địa chỉ kéo sao kê, `https` ngoài môi trường local                      | `https://api.exness.com/daily` |
| StatementTokenEnc | TEXT         | Token kéo sao kê, đã mã hóa (AAD `broker.statement_token:<tenant_uuid>`) | `v1:p9Q…`                    |
| Enabled           | BOOLEAN      | Tắt thì broker-svc ngừng dùng kết nối này                               | `true`                        |
| UpdatedBy         | UUID         | Admin sửa gần nhất                                                      | `adm-01`                      |
| UpdatedAt         | TIMESTAMPTZ  | Lúc sửa gần nhất                                                        | `2026-12-22 09:00`            |

---

## 13d. OutboxMessage – Sự kiện giao dịch tin cậy (Transactional Outbox)

Bảng lưu trữ sự kiện cùng transaction nghiệp vụ (Atomic commit) để `OutboxWorker` đọc và xuất bản qua EventBus, bảo đảm zero event loss. Dòng `PUBLISHED` tự xóa sau **7 ngày**; dòng `PENDING` không bao giờ bị xóa.

| Field       | Kiểu         | Ý nghĩa                                                   | Ví dụ                  |
| :---------- | :----------- | :-------------------------------------------------------- | :--------------------- |
| Id          | UUID         | Khóa chính                                                | `ob-001`               |
| Service     | VARCHAR(64)  | Dịch vụ tạo sự kiện                                       | `wallet-svc`           |
| Topic       | VARCHAR(120) | Topic đích                                                | `withdrawals-requested`|
| Key         | VARCHAR(120) | Partition key đảm bảo thứ tự xử lý                        | `tu-lan`               |
| Payload     | BYTEA        | Dữ liệu JSON của sự kiện                                  | `{"withdrawal_id":"..."}` |
| Status      | VARCHAR(24)  | `PENDING` / `PUBLISHED` (publish lỗi thì giữ `PENDING` và thử lại mãi; `FAILED` chỉ còn ở dữ liệu cũ) | `PUBLISHED`            |
| RetryCount  | INT          | Số lần đã thử xuất bản lại                                | `0`                    |
| LastError   | TEXT         | Chi tiết lỗi nếu publish thất bại                         | `null`                 |
| CreatedAt   | TIMESTAMPTZ  | Lúc tạo sự kiện (cùng transaction nghiệp vụ)              | `2026-10-12 09:00`     |
| PublishedAt | TIMESTAMPTZ  | Lúc xuất bản thành công qua EventBus                      | `2026-10-12 09:00:01`  |
| RequestId   | TEXT         | `X-Request-ID` của request tạo ra sự kiện, để tra log; `null` nếu không có | `0199a1b2-...` |
---

## 14. PayoutTransaction – Quản lý trạng thái lệnh rút trên blockchain BSC (EVM BEP-20)

Bảng quản lý việc ký và theo dõi phát lệnh rút từ ví nóng (`payout-svc`) ra mạng BNB Smart Chain (15 block confirmations).

| Field          | Kiểu          | Ý nghĩa                                                            | Ví dụ                                          |
| :------------- | :------------ | :----------------------------------------------------------------- | :--------------------------------------------- |
| WithdrawalId   | UUID          | Khóa chính, khớp với mã `Withdrawals.Id`                           | `wd-001`                                       |
| TenantId       | UUID          | Sàn                                                                | `t-exness`                                     |
| TenantUserId   | UUID          | Ai rút                                                             | `tu-lan`                                       |
| RecipientEmail | VARCHAR(255)  | Email nhận thông báo biên lai                                      | `lan@gmail.com`                                |
| ToAddress      | VARCHAR(42)   | Địa chỉ ví nhận BEP-20 (`0x` + 40 hex)                             | `0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed`   |
| Amount         | NUMERIC(28,6) | Số tiền rút W (trước phí), hiển thị trên biên lai                  | `400.000000`                                   |
| Fee            | NUMERIC(28,6) | Phí rút                                                            | `0.200000`                                     |
| ReceiveAmount  | NUMERIC(28,6) | Số tiền USDT thực chuyển sau trừ phí (USD = USDT)                  | `399.800000`                                   |
| TxHash         | VARCHAR(66)   | Băm giao dịch, lưu **trước khi** phát lên mạng (`0x` + 64 hex)     | `0x4f8b9e...`                                  |
| Status         | VARCHAR(24)   | `SIGNING` / `BROADCAST` / `CONFIRMED` / `FAILED` / `NEEDS_REVIEW`  | `CONFIRMED`                                    |
| BroadcastAt    | TIMESTAMPTZ   | Thời điểm giao dịch được phát lên mạng BSC                         | `2026-10-12 09:01`                             |
| ConfirmedBlock | BIGINT        | Số block BSC khi đủ 15 confirmations                               | `43521000`                                     |
| FailureReason  | VARCHAR(500)  | Lý do lỗi nếu revert / out of gas                                  | `null`                                         |
| UpdatedAt      | TIMESTAMPTZ   | Lúc cập nhật trạng thái gần nhất                                   | `2026-10-12 09:02`                             |
| RequestId      | TEXT          | Request yêu cầu chi trả (`auto-...` nếu là rút tự động), để tra log | `0199a1b2-...`                                 |

- Mỗi lệnh rút chỉ được ký và gửi **một lần**: `SIGNING` được ghi và TxHash được lưu trước khi gửi. Nếu xử lý lại một lệnh đã có TxHash thì chỉ theo dõi hash đó, không ký lệnh mới. Lệnh `SIGNING` đã có TxHash mà đứng yên quá 5 phút sẽ được poller chuyển sang `BROADCAST` để theo dõi.
- `FAILED` (wallet-svc hoàn tiền) chỉ khi chắc chắn tiền chưa đi: ký lỗi, mạng từ chối giao dịch, hoặc chain báo revert. Lỗi mạng không rõ kết quả thì giữ `BROADCAST`.
- Kiểm tra receipt trước rồi mới xét quá hạn 2 giờ (`NEEDS_REVIEW`). Admin chỉ được xác nhận/hoàn tiền ở wallet-svc khi lệnh đã `NEEDS_REVIEW` (trước đó payout-svc vẫn có thể gửi tiền); payout-svc không tự gửi lại tiền.
- **(mới)** Trước khi ký, payout-svc so yêu cầu với dòng `Withdrawals`: sai số tiền, địa chỉ, sàn hoặc user → `NEEDS_REVIEW` (không có TxHash) và báo admin; không có dòng đó hoặc nó không còn `PENDING` → bỏ yêu cầu và báo admin.
- Sự kiện trạng thái và email biên lai đi qua `outbox_messages` cùng transaction với thay đổi trạng thái.

---

## 14b. UserNotification – Thông báo người dùng (In-App Inbox)

Bảng `user_notifications` (bổ sung qua `migrations/000002_user_notifications.up.sql`) lưu thông báo in-app do `notification-svc` tạo khi tiêu thụ các sự kiện từ `EventBus` hoặc khởi tạo hệ thống.

| Field        | Kiểu         | Ý nghĩa                                                          | Ví dụ                       |
| :----------- | :----------- | :--------------------------------------------------------------- | :-------------------------- |
| Id           | UUID         | Khóa chính (`gen_random_uuid()`)                                 | `un-001`                    |
| TenantId     | UUID         | Thuộc sàn nào (`REFERENCES tenants(id)`)                         | `t-exness`                  |
| TenantUserId | UUID         | Người nhận (`REFERENCES tenant_users(id)`)                       | `tu-lan`                    |
| Topic        | VARCHAR(64)  | Chủ đề sự kiện nguồn (`system`, `broker.rebate-events`, v.v.)   | `withdrawals-status-updated` |
| Title        | VARCHAR(255) | Tiêu đề hiển thị                                                 | `Giải ngân On-Chain thành công` |
| Message      | TEXT         | Nội dung chi tiết thông báo                                      | `Bạn đã nhận 99.8 USDT. Mã lệnh: #WD-ABCDEF01` |
| Channel      | VARCHAR(32)  | Kênh phát hành (mặc định `IN_APP`)                               | `IN_APP`                    |
| Metadata     | JSONB        | Dữ liệu bổ sung dạng JSON (mặc định `{}`)                        | `{"kind":"withdrawal"}`     |
| Status       | VARCHAR(16)  | `UNREAD` / `READ` (mặc định `UNREAD`)                            | `UNREAD`                    |
| CreatedAt    | TIMESTAMPTZ  | Thời điểm tạo (`now()`)                                          | `2026-10-12 09:02`          |
| ReadAt       | TIMESTAMPTZ  | Thời điểm user đánh dấu đã đọc (`NULL` nếu chưa đọc)             | `null`                      |

- Index `ix_user_notifications_user (tenant_user_id, created_at DESC)` tối ưu truy vấn danh sách inbox theo thời gian mới nhất.

---

## 14c. Vận hành Admin: nhật ký, gói dịch vụ, hóa đơn, cờ (admin-svc)

Bổ sung qua `migrations/000006` đến `000026`, tách nhỏ để chạy được khi server cũ đang phục vụ:

| File | Nội dung | Bảng đang dùng bị khóa |
| :--- | :--- | :--- |
| `000006` | Bảng mới, trigger, seed | Không |
| `000007`–`000012` | Thêm cột, mỗi file một bảng: `admins`, `tenants`, `tenant_users`, `wallet_accounts`, `withdrawals`, `auto_withdraw_configs` | Một, chặn đọc và ghi, rất ngắn |
| `000013`–`000016` | Khóa ngoại từ bảng mới tới `admins`, `tenants`, `tenant_users`, `wallet_accounts` | Một, chỉ chặn ghi, rất ngắn |
| `000017`–`000018` | Khóa ngoại `approved_by`, `frozen_by` tới `admins` (`NOT VALID`) | Hai, chỉ chặn ghi, rất ngắn |
| `000019`–`000020` | `VALIDATE` các ràng buộc | Không chặn đọc hay ghi |
| `000021` | Điền `tenant_users.display_name`, mỗi transaction 1000 dòng | Chỉ khóa dòng |
| `000022` | Index của `auto_withdraw_configs` (`CONCURRENTLY`) | Không chặn đọc hay ghi |
| `000023` | `withdrawals.requested_by_admin`: admin làm thay thành viên, `NULL` khi thành viên tự làm | Một, chặn đọc và ghi, rất ngắn |
| `000024` | `auto_withdraw_configs.updated_by_admin`: admin lưu cài đặt gần nhất, `NULL` khi là thành viên | Một, chặn đọc và ghi, rất ngắn |
| `000025` | `payout_transactions.expires_at`: hạn chót ký trong giao dịch; dòng cũ là `NULL`, tính 7 ngày kể từ `broadcast_at` (hạn dài nhất từng ký cho lệnh trả qua vault; chuyển token trực tiếp không có hạn chót) | Một, chặn đọc và ghi, rất ngắn |
| `000026` | `payout_transactions.vault_address`, `chain_id`: vault và chain đã ký cho giao dịch, ghi cùng lúc với `tx_hash`; dòng cũ là `NULL` | Một, chặn đọc và ghi, rất ngắn |

- Dòng `payout_transactions` ký trước `000026` không được điền vault tự động, vì vault lúc ký có thể khác vault đang cấu hình. Các dòng này vẫn tự xác nhận khi giao dịch thành công; nếu không thì chuyển `NEEDS_REVIEW`, không bao giờ tự hoàn tiền. Muốn ít lệnh phải duyệt tay: trước khi deploy, chờ hết lệnh `SIGNING`/`BROADCAST`.
- Sau `000026`, liệt kê các lệnh chưa xong mà không lưu vault (chỉ đọc), rồi xử lý theo mục “Lệnh không lưu vault” của [`admin-operations-api.md`](../api/admin-operations-api.md):

```sql
SELECT p.withdrawal_id, p.tenant_id, w.status AS withdrawal_status, p.status AS payout_status,
       p.tx_hash, p.to_address, p.receive_amount, p.broadcast_at, p.expires_at, p.chain_id
FROM payout_transactions p
JOIN withdrawals w ON w.id = p.withdrawal_id
WHERE COALESCE(p.vault_address, '') = '' AND p.tx_hash <> ''
  AND w.status NOT IN ('CONFIRMED', 'FAILED')
ORDER BY p.broadcast_at;
```

- `cmd/migrate` đặt `lock_timeout` 2 giây và thử lại mỗi file tối đa 30 lần khi không lấy được khóa.
- File bắt đầu bằng `-- migrate:no-transaction` chạy ngoài transaction, các lệnh cách nhau bằng dòng `-- migrate:next`; file loại này phải chạy lại được.
- Nếu dừng giữa chừng, server cũ vẫn chạy bình thường; chạy lại `cmd/migrate` để làm tiếp. Chỉ khởi động server mới sau khi `cmd/migrate` báo thành công.

Quy tắc tính tiền: [mục 7 của `admin-operations-api.md`](../api/admin-operations-api.md).

### `admin_audit_logs` – Nhật ký thao tác admin

Chỉ thêm: trigger chặn `UPDATE`, `DELETE`, `TRUNCATE`. Ghi cùng transaction với thao tác. Không chứa secret.

| Field | Kiểu | Ý nghĩa |
| :--- | :--- | :--- |
| Id, CreatedAt | UUID, TIMESTAMPTZ | |
| AdminId | UUID | Người thao tác |
| Action | VARCHAR(64) | Ví dụ `plan.update`, `invoice.payment`, `flag.override.set` |
| Category | VARCHAR(24) | `WITHDRAWAL`, `WALLET`, `STATEMENT`, `TENANT`, `CONNECTION`, `TEAM`, `BILLING`, `FLAG` |
| TenantId | UUID | `null` = thao tác toàn hệ thống, chỉ `SUPER_ADMIN` thấy |
| TargetType, TargetId | VARCHAR(32), VARCHAR(64) | Đối tượng bị tác động |
| OldValue, NewValue | JSONB | Trước và sau |
| IpAddress, UserAgent | VARCHAR(64), VARCHAR(500) | |

### `plans` – Gói dịch vụ

| Field | Kiểu | Ý nghĩa |
| :--- | :--- | :--- |
| Tier | VARCHAR(16) | `STARTER` / `GROWTH` / `ENTERPRISE` |
| Name, Description | VARCHAR | |
| MonthlyPriceUsd | NUMERIC(20,6) | Giá niêm yết mỗi tháng |
| RevenueSharePct | NUMERIC(5,2) | % chia sẻ doanh thu |
| Limits | JSONB | `{members, trades, payouts, operators}`, `null` = không giới hạn |
| Features | JSONB | Mảng mã tính năng |
| IsPublic | BOOLEAN | Gói hiển thị công khai |
| ArchivedAt | TIMESTAMPTZ | Đã lưu trữ, không gán mới được |

### `subscriptions` – Thuê bao của sàn

Mỗi sàn tối đa một dòng đang chạy (`ended_at IS NULL`). Đổi điều khoản = đóng dòng cũ, mở dòng mới; các dòng đã đóng là lịch sử để tính MRR.

| Field | Kiểu | Ý nghĩa |
| :--- | :--- | :--- |
| TenantId, PlanId | UUID | |
| Status | VARCHAR(16) | Lưu `TRIALING`, `ACTIVE` hoặc `CANCELED`. API suy ra trạng thái hiện tại, gồm cả `PAST_DUE` |
| Cycle | VARCHAR(8) | `MONTHLY` / `YEARLY` |
| MonthlyPriceUsd, RevenueSharePct | NUMERIC(20,6), NUMERIC(5,2) | Giá tháng và tỷ lệ của gói **chụp lúc mở dòng**; sửa gói không đổi các dòng cũ |
| CustomPriceUsd | NUMERIC(20,6) | Giá **mỗi tháng** đã thỏa thuận, `null` = dùng MonthlyPriceUsd |
| StartedAt, EndedAt | TIMESTAMPTZ | Thời gian hiệu lực của dòng |
| CurrentPeriodStart, CurrentPeriodEnd | TIMESTAMPTZ | Kỳ đầu của dòng; các kỳ sau tính ra từ `Cycle`. Bắt đầu trước `StartedAt` nghĩa là dòng trước đã tính tiền kỳ này |
| TrialEndsAt | TIMESTAMPTZ | Hết dùng thử, bắt đầu tính phí |

### `invoices`, `invoice_payments` – Hóa đơn và tiền đã thu

| Field | Kiểu | Ý nghĩa |
| :--- | :--- | :--- |
| Number | VARCHAR(32) | Duy nhất, `INV-<YYYYMM>-<số thứ tự>`; có thể nhảy số |
| TenantId, SubscriptionId | UUID | Dòng thuê bao trả phí cuối cùng của tháng |
| PeriodStart, PeriodEnd | TIMESTAMPTZ | Tháng tính tiền theo giờ VN, không gồm mốc cuối |
| Status | VARCHAR(16) | `DRAFT` → `SENT` → `PAID`, hoặc `VOID`. `OVERDUE` không lưu, suy ra từ `DueAt` |
| Lines, TotalUsd | JSONB, NUMERIC(20,6) | Chốt lúc tạo, không tính lại |
| IssuedAt, DueAt | TIMESTAMPTZ | Đặt khi phát hành |

`invoice_payments`: `amount_usd` > 0, `method` (`CARD`/`BANK_TRANSFER`), `reference` (không trùng trong một hóa đơn), `note`, `paid_at`, `recorded_by`.

### `feature_flags`, `feature_flag_overrides` – Cờ tính năng

`feature_flags`: `key` (khóa chính), `name`, `description`, `enabled`, `updated_by`, `updated_at`. `feature_flag_overrides`: khóa chính (`flag_key`, `tenant_id`), `enabled`. Cờ tắt toàn cục thắng mọi ghi đè.

---

## 14d. Đối soát, dữ liệu lỗi, đối tác, KYC (migration `000028` đến `000046`, `000058` đến `000061`)

Chạy hết migration rồi mới khởi động server mới. Server cũ vẫn chạy đúng trên schema này: cột mới có giá trị mặc định, hoa hồng server cũ ghi vẫn vào thẳng Khả dụng với `held = false`.

**Khi deploy blue/green:** sàn chưa được báo đổi tuyến cho tới khi slot cũ đã dừng hẳn, nên bật broker-svc bản mới sau cùng. Server cũ không đọc `tree_history`, nên lệnh về trễ trong lúc hai slot cùng chạy sẽ chia sai tuyến. Server cũ cũng chưa kiểm thời gian chờ ví mới, KYC và giới hạn duyệt của OPERATOR. Server cũ không biết phí Zentrix: chỉ đặt mức phí đầu tiên **sau khi slot cũ đã dừng hẳn**, và khi đã có lệnh thu phí thì không quay về bản trước `000059`. `scripts/deploy.sh` từ chối bản cũ khi đã có mức phí; trigger trong database chặn server cũ giải ngân kỳ còn phí đang chờ và chặn thu hồi không ghi phần phí.

**Bảng mới**

| Bảng | Dùng để |
| :--- | :--- |
| `broker_settlements`, `broker_settlement_payments` | Kỳ đối soát với sàn và các lần sàn chuyển tiền. Số phải trả không lưu, luôn là tổng `transactions.rebate_usd` của kỳ |
| `settlement_rules` | Cách đối soát của từng sàn. Không có dòng nghĩa là thủ công. `last_cutoff` là kỳ theo lịch đã xử lý cuối cùng, `blocked_date` là ngày có sao kê lệch đang chặn realtime |
| `broker_wallets` | Ví sàn dùng để trả tiền, mỗi địa chỉ chỉ thuộc một sàn |
| `broker_deposits` | USDT treasury đã nhận. `tenant_id` trống khi chưa rõ của ai; `remaining_usd` là phần chưa trả cho kỳ nào |
| `deposit_cursors` | Đã đọc chain đến block nào, theo từng ví treasury |
| `platform_fee_rates` | Mức phí Zentrix USD/lot theo sàn và symbol, `*` là mặc định. Mỗi lần đổi đóng dòng cũ và mở dòng mới; lệnh dùng mức có hiệu lực tại giờ đóng lệnh |
| `platform_wallet`, `platform_ledgers` | Số dư ví Zentrix (một dòng duy nhất) và sổ cái của ví. Số dư luôn bằng tổng sổ cái |
| `platform_transfers` | Lần chuyển USDT từ treasury sang ví riêng của Zentrix, do admin nhập. Hủy thì giữ dòng, có lý do |
| `broker_statement_lines` | Lệnh và thu hồi đã nhận trong sao kê, để so với `transactions` |
| `ingest_failures` | Dữ liệu sàn bị từ chối, kèm nội dung gốc và lý do, để sửa rồi chạy lại |
| `statement_submissions` | Sao kê do tài khoản của sàn gửi, chờ `SUPER_ADMIN` duyệt |
| `tree_history` | Vị trí cũ trong cây. Lệnh chia theo vị trí tại giờ đóng lệnh. `changed_by` trống nghĩa là sàn đổi (từ 26/12 mọi thay đổi đều như vậy) |
| `notification_preferences` | User tắt email; không có dòng nghĩa là nhận hết |
| `partner_api_keys`, `partner_webhook_endpoints`, `partner_webhook_deliveries` | API và webhook cho đối tác. Khóa API chỉ lưu bản băm SHA-256. `partner_webhook_deliveries.request_id` là request tạo ra sự kiện, để tra log. Lượt gửi đã xong tự xóa sau **30 ngày** |
| `kyc_profiles`, `kyc_documents` | Hồ sơ KYC, mã hóa bằng `DATA_ENCRYPTION_KEY` |
| `support_tickets`, `support_messages` | Yêu cầu hỗ trợ. `category`: `WITHDRAWAL`, `COMMISSION`, `ACCOUNT`, `FEEDBACK` (góp ý, báo lỗi; thêm ở migration `000053`), `OTHER` |

**Cột mới**

| Cột | Ý nghĩa |
| :--- | :--- |
| `wallet_accounts.held_balance`, `wallet_ledgers.held_before/held_after` | Số dư Chờ đối soát |
| `commission_transactions.held` | `true` khi khoản này còn nằm trong Chờ đối soát |
| `transactions.settlement_id` | Kỳ đối soát đã nhận lệnh này; trống nghĩa là chưa vào kỳ nào |
| `transactions.platform_fee_usd` | Phí Zentrix của lệnh, cùng dấu với `rebate_usd`. `rebate_usd` vẫn là số sàn trả; phần chia cho F0, F1, F2 là `rebate_usd - platform_fee_usd` |
| `transactions.platform_fee_per_lot` | Mức phí đã dùng, trống khi không có mức nào |
| `transactions.platform_fee_held` | `true` khi phí chưa vào ví Zentrix vì kỳ chưa giải ngân |
| `transactions.clawback_reason` | Lý do thu hồi sàn gửi |
| `tenant_users.contact_email` | Email đã xác minh mà SSO của sàn đang báo; OTP và thông báo gửi tới đây. `users.email` là định danh đăng nhập dùng chung, không đổi |
| `tenant_users.status_reason`, `status_changed_at`, `status_changed_by` | Khóa / mở thành viên |
| `user_wallets.usable_at` | Trước mốc này chưa rút về địa chỉ đó được |
| `payout_transactions.queued_since`, `next_attempt_at`, `queue_reason` | Lệnh đang xếp hàng, chưa ký |
| `payout_transactions.send_error` | Lý do node không nhận giao dịch (migration `000061`); trống khi node đã nhận. Lệnh vẫn được theo dõi tới hạn rồi mới hoàn tiền, vì node khác có thể đã nhận |
| `tenants.billing_email` | Nơi nhận hóa đơn |
| `broker_settlements.carried_usd` | Tiền sàn trả dư ở các kỳ trước, trừ vào kỳ này |
| `broker_settlements.source` | `MANUAL`, `SCHEDULE` hoặc `REALTIME`. `created_by` trống khi hệ thống tạo |
| `broker_settlements.settled_usd` | Số phải trả chốt lúc giải ngân |
| `broker_settlement_payments.deposit_id` | Khoản USDT đã trả cho kỳ; trống khi admin nhập tay. `recorded_by` trống khi hệ thống ghi |

---

## 15. Ví dụ xuyên suốt

Toàn bộ các ví dụ ở trên ghép lại thành một câu chuyện:

1. **01/10** – Admin tạo sàn **Exness** (`t-exness`). Sàn báo **Minh** là F0 (`tu-minh`).
2. **03/10 14:00** – Sàn báo **Lan** là F1 của Minh (`tu-lan`); Lan đăng nhập bằng SSO Exness. Minh đặt R1 = 70% cho Lan (`ag-r1-1`).
3. **03/10 14:30** – Lan đặt R2 = 40% cho mọi F2 của mình (`ag-r2-1`).
4. **05/10 10:00** – Sàn báo **Hùng** là F2 của Lan (`tu-hung`, `LinkedAt = 05/10 10:00`), thêm tài khoản MT5 `51234567` (`ta-hung-1`).
5. **10/10** – Hùng giao dịch 125 lot XAUUSD, đóng lệnh 09:00. Sàn gửi dữ liệu lúc 15:00: P = 1,000 USD (`tx-001`).
   → Tra % theo giờ đóng lệnh: R1 = 70%, R2 = 40%.
   → Chia: **Minh 300, Lan 420, Hùng 280** (`ct-001`…`ct-003`), cộng vào ví từng người.
6. **11/10** – Lan nhập ví `0x5aae…` → `PENDING_OTP` → nhập đúng OTP → `ACTIVE` (`uw-lan`).
7. **12/10** – Lan rút 400 (`wd-001`): Khả dụng 420 → 20, Đang xử lý 400. Đủ 15 block → `CONFIRMED`, Đã rút = 400. Lan nhận 399.8 USDT.
8. **20/10 10:00** – Lan đổi R2 lên 50% (`ag-r2-2`). Lệnh cũ không bị tính lại.
9. **22/10** – Sàn thu hồi 200 USD của lệnh `tx-001` (`tx-002`, scalping).
   → Dùng % của lệnh gốc (70% / 40%), **không** dùng 50%.
   → Trừ: **Minh 60, Lan 84, Hùng 56** (`ct-004`…`ct-006`).
   → Ví Lan: 20 − 84 = **−64** → Lan không rút được cho tới khi hoa hồng mới bù đủ.

**Số dư cuối cùng:**

| Người | Khả dụng | Đang xử lý | Đã rút |
| :---- | :------- | :--------- | :----- |
| Minh  | 240      | 0          | 0      |
| Lan   | −64      | 0          | 400    |
| Hùng  | 224      | 0          | 0      |
