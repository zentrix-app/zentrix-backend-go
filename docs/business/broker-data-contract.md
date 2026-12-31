# Hợp đồng dữ liệu Sàn → Zentrix (v1)

> Bổ sung ngày 28/10/2026. Cập nhật 26/12/2026: tuyến đại lý F0/F1/F2 lấy từ dữ liệu của sàn (quyết định 1, mục 1, 4.1, 5, 8). Cập nhật 30/12/2026: một sàn có nhiều F0 (quyết định 2, mục 4.1). Đi kèm [`user-spec.md`](./user-spec.md) và [`../database/schema.md`](../database/schema.md).
> Đây là định dạng chuẩn phía Zentrix. Sàn nào có API riêng thì viết một adapter chuyển về định dạng này.

**Quyết định đã chốt**

1. *(đổi ngày 26/12/2026)* **Sàn là nguồn duy nhất của cây F0/F1/F2.** Sàn gửi cấp và người tuyến trên của từng khách; Zentrix tự áp dụng cho các lệnh đóng từ thời điểm đó, lệnh cũ không chia lại. Người dùng và Admin không tự đặt hay đổi tuyến trên Zentrix.
2. *(đổi ngày 30/12/2026)* **Một sàn có nhiều F0**, mỗi F0 một cây riêng. Lệnh của khách **chưa thuộc F0 nào** (kể cả tài khoản chưa xác định được chủ) **chờ**, chưa ghi tiền cho ai, và được chia khi sàn báo tuyến của khách.
3. Thu hồi hoa hồng (clawback) đi theo **sao kê hằng ngày**, **từng dòng một lệnh**.
4. Nhận dữ liệu theo **2 hướng**: sàn đẩy (webhook / upload sao kê) và Zentrix kéo (gọi API sao kê của sàn mỗi ngày).

---

## 1. Nguyên tắc

- **Sàn quyết định ai là F0, F1, F2 và ai thuộc ai** (`tier`, `parent_client_id`, mục 4.1). Tỷ lệ R1, R2 vẫn do F0 và F1 đặt trên Zentrix.
- Khách chưa từng đăng nhập Zentrix vẫn được chia tiền như mọi người; phần của họ nằm chờ trong ví đến khi họ đăng nhập.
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

### 4.1. `CLIENT_UPSERT`: khách và vị trí trong tuyến đại lý

```json
{
  "client_id": "exn-hung", "is_partner": false, "name": "Hung",
  "tier": "F2", "parent_client_id": "exn-lan", "tier_since": "2026-12-26T09:00:00Z"
}
```

| Field | Bắt buộc | Quy tắc |
| :---- | :------- | :------ |
| `client_id` | ✅ | Tối đa 100 ký tự |
| `is_partner` | ✅ | Chỉ lưu để tham khảo, không ảnh hưởng đến cây |
| `partner_code` | — | Chỉ lưu để tham khảo |
| `name` | — | Tên hiển thị, tối đa 200 ký tự, dùng đến khi khách đăng nhập Zentrix. Gửi tên mới thì tên được cập nhật |
| `tier` | — | `F0` / `F1` / `F2`. **Không gửi = dòng này không nói gì về tuyến**, vị trí đang lưu giữ nguyên |
| `parent_client_id` | Theo `tier` | `F0`: không được có. `F1`: bắt buộc, là `client_id` của F0. `F2`: `client_id` của F1, hoặc của F0 nếu khách không có đại lý; bỏ trống = khách chưa thuộc ai |
| `tier_since` | — | Vị trí có hiệu lực từ lúc nào. **Nên luôn gửi.** Không trước năm 2000, không ở tương lai (cho phép lệch 5 phút) |

Dòng bị **từ chối** khi: có `parent_client_id` hoặc `tier_since` mà thiếu `tier`; khách là tuyến trên của chính mình; `F0` có tuyến trên; `F1` thiếu tuyến trên.

**Cách tính tiền theo tuyến**

- Lệnh được chia theo tuyến **tại `close_time`**. Thay đổi áp dụng từ `tier_since`, kể cả khi lệnh đóng sau mốc đó đến muộn. Lệnh **đã chia** thì không chia lại.
- Khách đổi tuyến: mốc hiệu lực được làm tròn lên giây kế tiếp, và không sớm hơn lúc vị trí hiện tại của khách bắt đầu, cũng không sớm hơn lúc người tuyến trên trở thành F1 (hoặc F0).
- F2 không có đại lý (tuyến trên là một F0): **F0 đó giữ 100%**.
- Khách chưa thuộc ai (F2 không gửi `parent_client_id`, hoặc sàn chưa gửi `tier`): lệnh **chờ**. Khi sàn báo tuyến, lệnh được chia theo tuyến và tỷ lệ **tại mốc tuyến đó bắt đầu**. Lệnh chờ chưa tính vào công nợ của sàn.
- Chưa có R1 thì F0 giữ 100%; chưa có R2 thì F1 giữ toàn bộ phần của nhánh.

**Mốc mặc định của `tier_since`**: `occurred_at` với webhook, 00:00 UTC của `statement_date` với sao kê, không muộn hơn lúc nhận. Dòng lặp lại đúng `tier` và `parent_client_id` cũ mà không có `tier_since` thì giữ mốc cũ.

**Báo cáo nào mới hơn thì thắng**

- Thứ hạng của một dòng có `tier` là mốc **muộn hơn** giữa thời điểm báo cáo (`occurred_at`, hoặc 00:00 UTC của `statement_date`) và `tier_since` được gửi kèm. Dòng hạng thấp hơn không ghi đè dòng hạng cao hơn; bằng nhau thì dòng đến sau thắng.
- Nhờ vậy sao kê ngày sửa được một webhook đổi tuyến bị rớt trong cùng ngày, **với điều kiện sàn gửi `tier_since`**.
- Các field còn lại (`is_partner`, `partner_code`, `name`) theo thời điểm báo cáo như trước.

**Đổi vai trò**

- Mỗi sàn có **nhiều F0**. Báo thêm một F0 không ảnh hưởng đến các F0 khác.
- F1 chuyển sang F0 khác: gửi F1 đó với `parent_client_id` mới. Các F2 đi theo. R1 với F0 cũ kết thúc, F0 mới tự đặt R1; chưa đặt thì F0 mới giữ 100%.
- F0 thôi làm F0: chỉ áp dụng khi không còn F1 nào dưới họ, và không sớm hơn lúc F1 cuối cùng rời đi. Hãy chuyển các F1 trước, hoặc trong cùng một lần gửi.
- **Báo nhầm:** gửi vị trí đúng của người bị báo nhầm, với `tier_since` bằng mốc đã báo nhầm.
- F1 bị hạ xuống F2: R1, R2 của người đó kết thúc. Các F2 còn lại dưới họ chưa thuộc ai, lệnh của họ chờ, cho đến khi sàn báo tuyến mới hoặc người đó trở lại là F1.
- F1 lên F0: R1, R2 kết thúc. Các F2 dưới họ thành khách trực tiếp của F0 mới.
- **Mốc lùi về quá khứ** áp dụng cho cả những người đã rời đi: lệnh đến muộn, đóng sau mốc đó, chia theo cây đã sửa.

**Khi chưa áp dụng được**: dòng được giữ lại, tự thử lại khi dữ liệu liên quan đến, và Admin thấy trong trang của sàn.

| Lý do | Ý nghĩa |
| :---- | :------ |
| `parent_unknown` | Sàn chưa báo vị trí của người tuyến trên |
| `parent_not_f1` | Tuyến trên của F2 không phải F1 hay F0 |
| `parent_not_f0` | Tuyến trên của F1 không phải F0 |
| `has_agents` | F0 bị đổi vai trò khi vẫn còn F1 bên dưới |

Trong lúc chờ, lệnh của khách đó vẫn chia theo **vị trí đang lưu** và không chia lại sau này; khách chưa có vị trí thì lệnh chờ. Vì vậy hãy gửi **đại lý trước hoặc cùng lúc với khách của họ**; trong một webhook hay sao kê thì thứ tự dòng không quan trọng.

### 4.2. `ACCOUNT_UPSERT`: tài khoản MT thuộc khách nào

```json
{
  "client_id": "exn-8f3a21", "account_number": "51234567", "platform": "MT5",
  "account_type": "STANDARD", "currency": "USD", "status": "ACTIVE", "opened_at": "2026-10-05T10:05:00Z"
}
```

| Field | Bắt buộc | Quy tắc |
| :---- | :------- | :------ |
| `client_id` | ✅ | Khách chưa đăng nhập Zentrix vẫn nhận; tài khoản được gán chủ khi khách đăng nhập, hoặc khi có lệnh đầu tiên nếu sàn đã báo vị trí của khách |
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
| `account_number` | ✅ | Chưa từng thấy thì Zentrix tạo tài khoản chưa có chủ và lệnh **chờ**, nên hãy gửi `ACCOUNT_UPSERT` trước lệnh |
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
  "clients":   [ { "client_id": "...", "is_partner": true, "tier": "F1", "parent_client_id": "...", "tier_since": "2026-12-26T09:00:00Z" } ],
  "accounts":  [ { "client_id": "...", "account_number": "...", "platform": "MT5", "account_type": "STANDARD", "currency": "USD", "status": "ACTIVE" } ],
  "trades":    [ { "ticket": "...", "...": "như TRADE_CLOSED" } ],
  "clawbacks": [ { "original_ticket": "...", "...": "như mục 4.4" } ],
  "totals": { "trade_count": 1, "clawback_count": 1, "rebate_total_usd": "1000.000000", "clawback_total_usd": "200.000000" }
}
```

- Thứ tự xử lý: `clients` → `accounts` → `trades` → `clawbacks`. Tuyến trong `clients` được áp dụng **trước khi** chia các lệnh của cùng sao kê.
- `clients` nên có đủ mọi khách trong tuyến kèm `tier_since`: dòng không đổi thì không làm gì, dòng khác với dữ liệu đang lưu sẽ bù webhook bị rớt. Khách **không có** trong sao kê giữ nguyên vị trí.
- **`totals` phải khớp với các dòng** (số lượng và tổng tiền đã quy ra USD). Lệch thì **không áp dụng dòng nào**: sao kê bị coi là thiếu hoặc bị sửa, được ghi `FAILED`.
- Endpoint pull của sàn phải trả về đúng `statement_date` được hỏi.
- Mỗi lần nhận sao kê được lưu vào `BrokerStatement` (`PROCESSED` / `PARTIAL` / `FAILED`). Sao kê nhận khi ngày đó (UTC) chưa kết thúc vẫn được xử lý, nhưng Zentrix sẽ kéo lại sau khi ngày kết thúc.
- Dòng bị từ chối (sao kê và webhook) được lưu nguyên nội dung; khi sàn gửi lại đúng dòng đó và được nhận thì tự đóng. Ngày `PARTIAL` được kéo lại mỗi ngày một lần trong 7 ngày gần nhất.
- Giới hạn: `ticket`, `original_ticket`, `clawback_id` tối đa 120 ký tự; `symbol` tối đa 20; số tiền nhỏ hơn 10^14; `lots` nhỏ hơn 10^10. Không gửi `clawback_id` thì `original_ticket` tối đa 106 ký tự.

## 6. Phản hồi

```json
{
  "success": true, "status_code": 200, "message": "webhook processed",
  "data": { "accepted": 2, "rejected": 1, "errors": [ { "kind": "TRADE_CLOSED", "ref": "evt_03", "reason": "close_time is required" } ] }
}
```

- **`success: true` không có nghĩa là mọi dòng đã được nhận.** Luôn xem `data.rejected`; `data.errors` chỉ có khi có dòng bị từ chối.
- `ref`: với webhook là `event_id`; với sao kê là `client_id`, `account_number`, `ticket` hoặc `clawback_id` của dòng.
- Khi lỗi (400, 401, 503): `success` là `false`, không có `data`, lý do nằm trong `message`.

| HTTP | Ý nghĩa | Sàn cần làm |
| :--- | :------ | :---------- |
| 200 | Đã xử lý; dòng lỗi liệt kê trong `data.errors` | Sửa các dòng lỗi rồi gửi lại (các dòng đã nhận sẽ không bị tính 2 lần) |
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
- Sàn lấy được `tier`, `parent_client_id` và `tier_since` từ đâu (hệ thống IB, CRM), và cập nhật sau bao lâu khi khách đổi đại lý? Báo muộn thì các lệnh đã chia trong lúc chờ không được chia lại.
- Tuyến của sàn có nhiều hơn 3 cấp không? Nếu có, sàn cần quy về F0 / F1 / F2 trước khi gửi.
- Mỗi khách của sàn có luôn thuộc về một F0 không? Khách không thuộc F0 nào thì lệnh của họ chờ mãi.
