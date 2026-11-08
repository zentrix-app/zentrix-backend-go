---
type: reference
created: 2026-10-27
updated: 2026-11-01
---

# Domain Quick Reference & Documentation Index

> ⚠️ **SINGLE SOURCE OF TRUTH (SSOT):** Toàn bộ nghiệp vụ và thiết kế cơ sở dữ liệu được định nghĩa duy nhất tại [docs/](docs/). Khi có bất kỳ mâu thuẫn nào giữa code/memory với docs, tài liệu trong `docs/` luôn luôn đúng.

---

## 1. Key Invariants & Constants (Tra cứu nhanh)

- **Số học & Làm tròn:** `NUMERIC(20,6)`, làm tròn sàn 6 chữ số thập phân (`math.Floor(x * 1e6) / 1e6`). Phần dư sau chia dồn về người chia ($F_0$ hoặc $F_1$).
- **Mốc chốt Rebate:** Tuyệt đối căn cứ vào **Giờ đóng lệnh** (`ClosedAt`), không phụ thuộc giờ mở lệnh hay giờ nhận dữ liệu.
- **Tỷ giá & Phí rút:** 1 USD = 1 USDT. Phí cố định 0.2 USDT (trừ vào số tiền rút). Rút tối thiểu 10 USDT.
- **Mạng Payout & Block:** Duy nhất mạng BNB Chain (BEP-20) ví EVM `0x...`. Đủ 15 block confirmation mới xác nhận `CONFIRMED`.
- **Xác thực ví:** OTP email hiệu lực 15 phút, khóa sau 5 lần nhập sai.
- **Thu hồi (Clawback):** Trừ theo % tại giờ đóng lệnh gốc vào số dư Khả dụng (`AvailableBalance` có thể âm, khóa rút cho đến khi bù đủ).
- **Tiếp nhận dữ liệu sàn & Idempotency:** Sàn đẩy qua Webhook HMAC (`POST /api/v1/brokers/webhooks/{broker}`) hoặc Upload sao kê; Zentrix tự động kéo sao kê ngày hôm trước (`BROKER_STATEMENT_SOURCES`). Lệnh rớt webhook được bù qua sao kê daily; Clawback **chỉ** nhận qua sao kê daily, webhook từ chối. Mọi dòng dữ liệu idempotent theo khóa (`ticket`, `clawback_id`, `account_number`, `client_id`).
- **Lệnh tài khoản vô chủ (Unassigned Account):** Khi tài khoản giao dịch chưa liên kết user trên Zentrix, F0 của sàn giữ 100% hoa hồng (tương tự F2 chưa liên kết).

---

## 2. Deep Links to SSOT Documentation

| Chủ đề nghiệp vụ | Tài liệu chi tiết (SSOT) |
| :--- | :--- |
| **Phân quyền & Hiển thị** (Giấu tuyến trên, minh bạch tuyến dưới) | [user-spec.md#1-vai-trò-và-quyền-xem](docs/business/user-spec.md) |
| **Cây đại lý 3 tầng** (F0 → F1 → F2, F2 không có tuyến dưới) | [user-spec.md#2-cây-giới-thiệu](docs/business/user-spec.md) |
| **Giao kèo % hoa hồng** (R1 riêng từng F1, R2 chung cho các F2) | [user-spec.md#3-giao-kèo--hoa-hồng](docs/business/user-spec.md) |
| **Công thức tính chia tiền** (2 bước cắt bánh, bảo toàn P) | [user-spec.md#4-cách-chia-tiền](docs/business/user-spec.md) |
| **Thu hồi hoa hồng (Clawback)** (Trừ cả 3 theo % cũ, âm khả dụng) | [user-spec.md#45-mới-khi-sàn-thu-hồi-hoa-hồng-đã-trả](docs/business/user-spec.md) |
| **Đăng ký ví & Xác thực OTP** (EVM BEP-20, OTP 15 phút) | [user-spec.md#5-đăng-ký-ví-rút-tiền-xác-thực-bằng-otp-email](docs/business/user-spec.md) |
| **Quy trình & Vòng đời rút tiền** (15 blocks, xử lý 2h review) | [user-spec.md#6-rút-tiền](docs/business/user-spec.md) |
| **Hợp đồng dữ liệu Sàn (Broker Contract)** (Webhook HMAC, Pull daily statement, Idempotency, Clawback) | [broker-data-contract.md](docs/business/broker-data-contract.md) |
| **17 Database Tables Schema** (Tenants, Users, Admins, TenantUsers, TradingAccounts, Agreements, Transactions, Ledgers...) | [schema.md](docs/database/schema.md) |
| **Sơ đồ quan hệ thực thể (ERD)** | [erd.drawio](docs/database/erd.drawio) |
