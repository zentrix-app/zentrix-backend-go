# Hợp đồng dữ liệu Sàn → Zentrix (v1)

> Bổ sung ngày 28/10/2026. Đi kèm [`user-spec.md`](./user-spec.md) và [`../database/schema.md`](../database/schema.md).
> Đây là định dạng chuẩn phía Zentrix. Sàn nào có API riêng thì viết một adapter chuyển về định dạng này.

**Quyết định đã chốt**

1. Sàn **có thể** gửi cờ partner/IB của khách. Đây chỉ là **gợi ý** cho Admin khi tạo F0, không tự động đổi cây.
2. Lệnh của tài khoản **chưa xác định được chủ** trên Zentrix: **F0 của sàn giữ 100%** (giống F2 chưa liên kết).
3. Thu hồi hoa hồng (clawback) đi theo **sao kê hằng ngày**, **từng dòng một lệnh**.
4. Nhận dữ liệu theo **2 hướng**: sàn đẩy (webhook / upload sao kê) và Zentrix kéo (gọi API sao kê của sàn mỗi ngày).

---

## 1. Nguyên tắc

- **Sàn không quyết định F0/F1/F2.** Cây do Zentrix dựng: Admin tạo F0, người dùng nhập mã giới thiệu.
- Định danh khách là `client_id` của sàn, **phải trùng với `sub` trong SSO**. Không dùng email.
- Tiền và lot gửi dạng **chuỗi thập phân** (`"1000.000000"`), không dùng số thực.
- Mọi thời điểm theo RFC3339, nên dùng UTC. **`close_time` bắt buộc**: thiếu thì từ chối, không bao giờ lấy giờ hiện tại thay.
- Field lạ (gõ sai tên) bị **từ chối**, để không âm thầm thành giá trị rỗng.
- Mọi dòng đều **idempotent** theo khóa riêng (`ticket`, `clawback_id`, `account_number`, `client_id`), nên gửi lại bao nhiêu lần cũng an toàn.

## 2. Các kênh

| Hướng | Kênh | Endpoint | Xác thực | Nội dung |
| :---- | :--- | :------- | :------- | :------- |
| Sàn đẩy | Webhook | `POST /api/v1/brokers/webhooks/{broker}` | Chữ ký HMAC theo sàn | `CLIENT_UPSERT`, `ACCOUNT_UPSERT`, `TRADE_CLOSED` (gần thời gian thực) |
| Sàn đẩy | Upload sao kê | `POST /api/v1/brokers/{broker}/statements` | Token SUPER_ADMIN | Sao kê ngày (mục 5) |
| Zentrix kéo | Pull sao kê | Zentrix gọi `GET {url}?date=YYYY-MM-DD` của sàn | `Authorization: Bearer {token}` | Sao kê ngày (mục 5) |
| Admin | Kéo lại một ngày | `POST /api/v1/brokers/{broker}/statements/pull?date=` | Token admin (OPERATOR chỉ trong sàn được giao) | |
| Admin | CSV lệnh | `POST /api/v1/brokers/reports/csv` | Token SUPER_ADMIN | Chỉ lệnh |

- Zentrix tự kéo sao kê của **ngày hôm trước (UTC)** sau giờ `BROKER_STATEMENT_PULL_HOUR_UTC` (mặc định 2h). Lỗi thì 15 phút sau thử lại.
- Sao kê lặp lại các lệnh trong ngày, nên **lệnh nào webhook bị rớt sẽ được bù** khi xử lý sao kê.
- **Clawback chỉ nhận qua sao kê**, webhook từ chối.

## 3. Webhook

```http
POST /api/v1/brokers/webhooks/exness
X-Zentrix-Timestamp: 1761638400
X-Zentrix-Signature: sha256=<hex(HMAC-SHA256(secret, timestamp + "." + raw body))>
```

```json
{
  "schema_version": "1.0",
  "events": [
    { "event_id": "evt_01", "event_type": "TRADE_CLOSED", "occurred_at": "2026-10-10T09:00:05Z", "data": { } }
  ]
}
```

| Field | Quy tắc |
| :---- | :------ |
| `schema_version` | `"1.0"` |
| `events` | 1 đến 1.000 event |
| `event_id` | Để đối chiếu log; trùng lặp được xử lý bằng khóa của từng loại dữ liệu |
| `event_type` | `CLIENT_UPSERT` / `ACCOUNT_UPSERT` / `TRADE_CLOSED` |
| `occurred_at` | Thời điểm phát sinh phía sàn. **Không** dùng để tra % |

- **Tenant lấy từ chữ ký**: mỗi secret gắn cứng với một tenant (bảng `broker_connections`, hoặc `BROKER_WEBHOOK_SECRETS` khi sàn chưa có dòng trong DB). Body không được có `tenant_id`.
- Timestamp lệch quá 5 phút bị từ chối.

## 4. Các loại dữ liệu

### 4.1. `CLIENT_UPSERT`: khách là partner/IB?

```json
{ "client_id": "exn-minh", "is_partner": true, "partner_code": "P-12345" }
```

| Field | Bắt buộc | Lưu vào `BrokerClient` |
| :---- | :------- | :--------------------- |
| `client_id` | ✅ | `ExternalClientId` |
| `is_partner` | ✅ | `IsPartner` |
| `partner_code` | — | `PartnerCode` |

Báo cáo cũ hơn (ví dụ sao kê đến muộn) không ghi đè báo cáo mới hơn. Admin xem danh sách qua `GET /api/v1/brokers/{broker}/partners` để chọn người làm F0.

### 4.2. `ACCOUNT_UPSERT`: tài khoản MT thuộc khách nào

```json
{
  "client_id": "exn-8f3a21", "account_number": "51234567", "platform": "MT5",
  "account_type": "STANDARD", "currency": "USD", "status": "ACTIVE", "opened_at": "2026-10-05T10:05:00Z"
}
```

| Field | Bắt buộc | Quy tắc |
| :---- | :------- | :------ |
| `client_id` | ✅ | Khách chưa đăng nhập Zentrix vẫn nhận; tài khoản sẽ được gán chủ khi khách đăng nhập |
| `account_number` | ✅ | Duy nhất trong sàn. **Không chuyển được sang khách khác** |
| `platform` | ✅ | `MT4` / `MT5` |
| `account_type` + `currency` | ✅ | `STANDARD` + `USD`, hoặc `CENT` + `USC`. Không được đổi sau khi đã báo |
| `status` | ✅ | `ACTIVE` / `ARCHIVED` (được đổi) |

### 4.3. `TRADE_CLOSED`: lệnh đã đóng có hoa hồng

```json
{
  "ticket": "88812345", "account_number": "51234567", "symbol": "XAUUSD", "lots": "125.00",
  "open_time": "2026-10-10T08:00:00Z", "close_time": "2026-10-10T09:00:00Z",
  "rebate_amount": "1000.000000", "rebate_currency": "USD"
}
```

| Field | Bắt buộc | Quy tắc |
| :---- | :------- | :------ |
| `ticket` | ✅ | Duy nhất trong sàn |
| `account_number` | ✅ | Chưa từng thấy thì Zentrix tạo tài khoản chưa có chủ. **F0 giữ 100%** |
| `symbol` | ✅ | |
| `lots` | ✅ | Lớn hơn 0, tối đa 2 chữ số thập phân |
| `open_time` | — | Chỉ để tham khảo |
| `close_time` | ✅ | **Mốc tra % và kiểm tra giờ liên kết** |
| `rebate_amount` | ✅ | ≥ 0, tối đa 6 chữ số thập phân. **Không âm** (thu hồi dùng clawback) |
| `rebate_currency` | ✅ | Phải trùng với tiền tệ của tài khoản. USC sẽ được chia 100 |

### 4.4. Clawback (chỉ có trong sao kê): thu hồi theo từng lệnh

```json
{
  "clawback_id": "CB-2026-10-22-88812345", "original_ticket": "88812345", "account_number": "51234567",
  "amount": "200.000000", "currency": "USD", "reason": "SCALPING"
}
```

| Field | Bắt buộc | Quy tắc |
| :---- | :------- | :------ |
| `clawback_id` | — | Bỏ trống thì Zentrix dùng `CB-{statement_date}-{original_ticket}` (một lần thu hồi cho mỗi lệnh trong mỗi kỳ sao kê) |
| `original_ticket` | ✅ | Thu hồi theo % của **lệnh gốc** (`R1Used`/`R2Used`) |
| `account_number` | ✅ | Tài khoản của lệnh gốc |
| `amount` | ✅ | Số **dương**. Nhiều kỳ có thể thu hồi cùng một lệnh, nhưng **tổng không vượt quá hoa hồng gốc** |
| `currency` | ✅ | Trùng với tiền tệ của tài khoản |
| `reason` | ✅ | `SCALPING` / `FRAUD` / `CHARGEBACK` / `OTHER` |

## 5. Sao kê hằng ngày

```json
{
  "schema_version": "1.0",
  "statement_date": "2026-10-22",
  "clients":   [ { "client_id": "...", "is_partner": true } ],
  "accounts":  [ { "client_id": "...", "account_number": "...", "platform": "MT5", "account_type": "STANDARD", "currency": "USD", "status": "ACTIVE" } ],
  "trades":    [ { "ticket": "...", "...": "như TRADE_CLOSED" } ],
  "clawbacks": [ { "original_ticket": "...", "...": "như mục 4.4" } ],
  "totals": { "trade_count": 1, "clawback_count": 1, "rebate_total_usd": "1000.000000", "clawback_total_usd": "200.000000" }
}
```

- Thứ tự xử lý: `clients` → `accounts` → `trades` → `clawbacks`.
- **`totals` phải khớp với các dòng** (số lượng và tổng tiền đã quy ra USD). Lệch thì **không áp dụng dòng nào**: sao kê bị coi là thiếu hoặc bị sửa, được ghi `FAILED`.
- Endpoint pull của sàn phải trả về đúng `statement_date` được hỏi.
- Mỗi lần nhận sao kê được lưu vào `BrokerStatement` (`PROCESSED` / `PARTIAL` / `FAILED`).

## 6. Phản hồi

```json
{ "accepted": 2, "rejected": 1, "errors": [ { "kind": "TRADE_CLOSED", "ref": "evt_03", "reason": "close_time is required" } ] }
```

| HTTP | Ý nghĩa | Sàn cần làm |
| :--- | :------ | :---------- |
| 200 | Đã xử lý; dòng lỗi liệt kê trong `errors` | Sửa các dòng lỗi rồi gửi lại (các dòng đã nhận sẽ không bị tính 2 lần) |
| 400 | Envelope sai (phiên bản, JSON, totals lệch) | Sửa toàn bộ request |
| 401 | Chữ ký sai, sàn lạ, timestamp lệch | Kiểm tra secret, đồng hồ |
| 503 | Zentrix tạm lỗi (DB/EventBus) | Gửi lại sau |

## 7. Cấu hình (phía Zentrix)

```bash
# Webhook: code:tenant-uuid:secret (secret ≥ 32 ký tự, không có dấu phẩy)
BROKER_WEBHOOK_SECRETS="exness:<TENANT_UUID>:<secret>"
# Pull sao kê: code|tenant-uuid|https-url|token
BROKER_STATEMENT_SOURCES="exness|<TENANT_UUID>|https://partner.exness.example/statements|<token>"
BROKER_STATEMENT_PULL_HOUR_UTC=2
```

## 8. Cần xác nhận với sàn

- `client_id` trong dữ liệu có **đúng bằng** `sub` của SSO không? Nếu không, cần thêm bảng ánh xạ.
- Sàn đã có API sao kê chưa, theo định dạng nào? Nếu định dạng khác thì viết adapter.
- Cờ partner/IB nằm ở đâu: trong SSO (`id_token`) hay chỉ trong API partner?
