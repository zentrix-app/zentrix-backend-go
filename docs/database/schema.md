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

Người vận hành Zentrix. Đăng nhập riêng (email + mật khẩu + 2FA), **không** qua SSO của sàn. Dùng để tạo F0 và xử lý lệnh rút cần duyệt tay.

| Field         | Kiểu         | Ý nghĩa                                  | Ví dụ                 |
| :------------ | :----------- | :--------------------------------------- | :-------------------- |
| Id            | UUID         | Mã admin                                 | `adm-01`              |
| Email         | VARCHAR(255) | Email đăng nhập                          | `ops@zentrix.io`      |
| PasswordHash  | VARCHAR(255) | Mật khẩu đã băm (bcrypt)                 | `$2a$10$Xk…`          |
| TotpSecretEnc | TEXT         | Khóa 2FA (Google Authenticator), đã mã hóa | `v1:a9Fz…`          |
| Role          | VARCHAR(24)  | `SUPER_ADMIN` / `OPERATOR`               | `OPERATOR`            |
| Status        | VARCHAR(24)  | `ACTIVE` / `DISABLED`                    | `ACTIVE`              |
| LastLoginAt   | TIMESTAMPTZ  | Lần đăng nhập gần nhất                   | `2026-10-24 07:00`    |

---

## 4. TenantUser – Vị trí của user trong cây đại lý của một sàn

Bảng trung tâm. Một dòng = một người trên một sàn, cho biết người đó là F0/F1/F2 và đứng dưới ai.

| Field              | Kiểu         | Ý nghĩa                                                                                       | Ví dụ (Hùng)        |
| :----------------- | :----------- | :-------------------------------------------------------------------------------------------- | :------------------ |
| Id                 | UUID         | Mã thành viên                                                                                 | `tu-hung`           |
| TenantId           | UUID         | Thuộc sàn nào                                                                                 | `t-exness`          |
| UserId             | BIGINT       | Là người dùng nào                                                                             | `1003`              |
| ExternalUserUuid   | VARCHAR(100) | Mã của user **bên sàn** (`sub` trong SSO). Dùng để nhận diện khi đăng nhập. Duy nhất trong 1 sàn | `exn-8f3a21`     |
| Role               | VARCHAR(4)   | `F0` / `F1` / `F2`                                                                            | `F2`                |
| ReferralCode       | VARCHAR(20)  | Mã giới thiệu để người khác nhập. **Chỉ F0 và F1 có**, F2 để trống                            | `null`              |
| ParentTenantUserId | UUID         | Tuyến trên trực tiếp. F0 để trống. F2 chưa liên kết cũng để trống                             | `tu-lan`            |
| LinkedAt           | TIMESTAMPTZ  | Lúc nhập mã giới thiệu. Chỉ lệnh **đóng sau** giờ này mới chia hoa hồng                       | `2026-10-05 10:00`  |
| Status             | VARCHAR(24)  | `ACTIVE` / `SUSPENDED` / `DISABLED`                                                           | `ACTIVE`            |
| CreatedAt          | TIMESTAMPTZ  | Lúc tạo                                                                                       | `2026-10-05 09:50`  |

> **(28/10/2026)** Lần đầu đăng nhập SSO, hệ thống tạo dòng ở trạng thái **chưa liên kết** (`Role = F2`, `ParentTenantUserId` trống). Admin tạo F0 sẽ **nâng cấp chính dòng này** thay vì tạo dòng mới. Mỗi sàn chỉ có **một F0** (unique index `ux_tenant_users_one_f0`).

**Cả cây trong ví dụ:**

| Id        | Người | Role | ReferralCode | ParentTenantUserId | LinkedAt           |
| :-------- | :---- | :--- | :----------- | :----------------- | :----------------- |
| `tu-minh` | Minh  | F0   | `MINH888`    | `null`             | `null`             |
| `tu-lan`  | Lan   | F1   | `LAN2025`    | `tu-minh`          | `2026-10-03 14:00` |
| `tu-hung` | Hùng  | F2   | `null`       | `tu-lan`           | `2026-10-05 10:00` |

---

## 5. TradingAccount – Tài khoản giao dịch MT4/MT5

Một trader có thể có nhiều tài khoản trên cùng một sàn. Hoa hồng của mọi tài khoản đều tính cho trader đó.

| Field         | Kiểu        | Ý nghĩa                                                    | Ví dụ              |
| :------------ | :---------- | :--------------------------------------------------------- | :----------------- |
| Id            | UUID        | Mã tài khoản trong hệ thống                                | `ta-hung-1`        |
| TenantId      | UUID        | Thuộc sàn nào                                              | `t-exness`         |
| TenantUserId  | UUID        | Của ai. **Trống** khi khách chưa có membership trên Zentrix (lệnh của tài khoản này: F0 giữ 100%) | `tu-hung` |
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
| TenantUserId          | UUID          | Trader đặt lệnh. **Trống** khi tài khoản chưa có chủ (F0 giữ 100%)                 | `tu-hung`           | `tu-hung`           |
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
| Status                | VARCHAR(16)   | `PENDING` (chưa chia) / `PROCESSED` (đã chia) / `FAILED`                           | `PROCESSED`         | `PROCESSED`         |
| ReceivedAt            | TIMESTAMPTZ   | Lúc sàn gửi dữ liệu về (**không** dùng để tra %)                                   | `2026-10-10 15:00`  | `2026-10-22 11:00`  |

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
| AvailableBalance | NUMERIC(20,6) | **Khả dụng** – rút được. **Có thể âm** khi bị thu hồi sau khi đã rút    | `-64.000000`            |
| PendingBalance   | NUMERIC(20,6) | **Đang xử lý** – đang nằm trong lệnh rút chưa xong                      | `0.000000`              |
| TotalWithdrawn   | NUMERIC(20,6) | **Đã rút** – tổng đã rút thành công từ trước đến nay                    | `400.000000`            |
| RowVersion       | BIGINT        | Tăng 1 mỗi lần cập nhật, chống 2 thao tác ghi đè nhau                   | `5`                     |
| Status           | VARCHAR(16)   | `ACTIVE` / `FROZEN` (khóa ví)                                           | `ACTIVE`                |

---

## 10. WalletLedger – Sổ cái (lịch sử thay đổi số dư)

Mỗi lần số dư thay đổi là **một dòng**, không bao giờ sửa hay xóa. Cộng dồn sổ cái phải ra đúng số dư trong `WalletAccount`.

| Field           | Kiểu          | Ý nghĩa                                                                                                              | Ví dụ              |
| :-------------- | :------------ | :------------------------------------------------------------------------------------------------------------------- | :----------------- |
| Id              | UUID          | Mã dòng                                                                                                              | `wl-lan-1`         |
| TenantId        | UUID          | Sàn                                                                                                                  | `t-exness`         |
| WalletAccountId | UUID          | Ví nào                                                                                                               | `wa-lan`           |
| Type            | VARCHAR(24)   | `COMMISSION` / `CLAWBACK` / `WITHDRAW_HOLD` / `WITHDRAW_SUCCESS` / `WITHDRAW_REFUND` / `ADJUSTMENT`                  | `COMMISSION`       |
| Amount          | NUMERIC(20,6) | Số tiền thay đổi (luôn dương; tăng hay giảm xem cột trước/sau)                                                       | `420.000000`       |
| AvailableBefore | NUMERIC(20,6) | Khả dụng trước                                                                                                       | `0.000000`         |
| AvailableAfter  | NUMERIC(20,6) | Khả dụng sau                                                                                                         | `420.000000`       |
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
| Status          | VARCHAR(16)   | `PENDING` → `BROADCAST` → `CONFIRMED`, hoặc `FAILED` / `NEEDS_REVIEW`                    | `CONFIRMED`                                  |
| TxHash          | VARCHAR(66)   | Mã giao dịch trên BscScan, có khi đã gửi lên chain                                       | `0x9c1f…e2a4`                                |
| IdempotencyKey  | VARCHAR(64)   | Mã app gửi kèm mỗi lần bấm rút. Bấm 2 lần cùng mã → chỉ tạo 1 lệnh                       | `b7d2c9e0-…`                                 |
| RequestedAt     | TIMESTAMPTZ   | Lúc tạo lệnh                                                                             | `2026-10-12 10:00`                           |
| BroadcastAt     | TIMESTAMPTZ   | Lúc gửi lên chain                                                                        | `2026-10-12 10:01`                           |
| ConfirmedBlock  | BIGINT        | Block chứa giao dịch. Đủ 15 block sau đó thì `CONFIRMED`                                 | `43128765`                                   |
| CompletedAt     | TIMESTAMPTZ   | Lúc kết thúc (thành công hoặc thất bại)                                                  | `2026-10-12 10:02`                           |
| FailureReason   | VARCHAR(500)  | Lý do thất bại                                                                           | `null`                                       |
| ReviewedBy      | UUID          | Admin xử lý tay (khi `NEEDS_REVIEW`)                                                     | `null`                                       |

---

## 13b. BrokerClient – Thông tin khách do sàn báo (mới)

Từ `CLIENT_UPSERT`. Chỉ là **gợi ý** cho Admin chọn F0, không tự đổi cây.

| Field            | Kiểu         | Ý nghĩa                                         | Ví dụ              |
| :--------------- | :----------- | :---------------------------------------------- | :----------------- |
| TenantId         | UUID         | Sàn (khóa chính cùng `ExternalClientId`)        | `t-exness`         |
| ExternalClientId | VARCHAR(100) | `client_id` của sàn                             | `exn-minh`         |
| IsPartner        | BOOLEAN      | Sàn báo là partner/IB                           | `true`             |
| PartnerCode      | VARCHAR(100) | Mã partner bên sàn                              | `P-12345`          |
| ReportedAt       | TIMESTAMPTZ  | Thời điểm của báo cáo; báo cáo cũ không ghi đè báo cáo mới | `2026-10-22 00:00` |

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


---

## 13d. OutboxMessage – Sự kiện giao dịch tin cậy (Transactional Outbox)

Bảng lưu trữ sự kiện cùng transaction nghiệp vụ (Atomic commit) để `OutboxWorker` đọc và xuất bản qua EventBus, bảo đảm zero event loss.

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

- Mỗi lệnh rút chỉ được ký và gửi **một lần**: `SIGNING` được ghi và TxHash được lưu trước khi gửi. Nếu xử lý lại một lệnh đã có TxHash thì chỉ theo dõi hash đó, không ký lệnh mới. Lệnh `SIGNING` đã có TxHash mà đứng yên quá 5 phút sẽ được poller chuyển sang `BROADCAST` để theo dõi.
- `FAILED` (wallet-svc hoàn tiền) chỉ khi chắc chắn tiền chưa đi: ký lỗi, mạng từ chối giao dịch, hoặc chain báo revert. Lỗi mạng không rõ kết quả thì giữ `BROADCAST`.
- Kiểm tra receipt trước rồi mới xét quá hạn 2 giờ (`NEEDS_REVIEW`). Admin chỉ được xác nhận/hoàn tiền ở wallet-svc khi lệnh đã `NEEDS_REVIEW` (trước đó payout-svc vẫn có thể gửi tiền); payout-svc không tự gửi lại tiền.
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
| Message      | TEXT         | Nội dung chi tiết thông báo                                      | `Giao dịch rút tiền...`     |
| Channel      | VARCHAR(32)  | Kênh phát hành (mặc định `IN_APP`)                               | `IN_APP`                    |
| Metadata     | JSONB        | Dữ liệu bổ sung dạng JSON (mặc định `{}`)                        | `{"kind":"withdrawal"}`     |
| Status       | VARCHAR(16)  | `UNREAD` / `READ` (mặc định `UNREAD`)                            | `UNREAD`                    |
| CreatedAt    | TIMESTAMPTZ  | Thời điểm tạo (`now()`)                                          | `2026-10-12 09:02`          |
| ReadAt       | TIMESTAMPTZ  | Thời điểm user đánh dấu đã đọc (`NULL` nếu chưa đọc)             | `null`                      |

- Index `ix_user_notifications_user (tenant_user_id, created_at DESC)` tối ưu truy vấn danh sách inbox theo thời gian mới nhất.

---

## 15. Ví dụ xuyên suốt

Toàn bộ các ví dụ ở trên ghép lại thành một câu chuyện:

1. **01/10** – Admin tạo sàn **Exness** (`t-exness`) và F0 **Minh** (`tu-minh`, mã `MINH888`).
2. **03/10 14:00** – **Lan** đăng nhập bằng SSO Exness, nhập mã `MINH888` → thành F1 (`tu-lan`). Minh đặt R1 = 70% cho Lan (`ag-r1-1`).
3. **03/10 14:30** – Lan đặt R2 = 40% cho mọi F2 của mình (`ag-r2-1`).
4. **05/10 10:00** – **Hùng** đăng nhập, nhập mã `LAN2025` → thành F2 (`tu-hung`, `LinkedAt = 05/10 10:00`), thêm tài khoản MT5 `51234567` (`ta-hung-1`).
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
