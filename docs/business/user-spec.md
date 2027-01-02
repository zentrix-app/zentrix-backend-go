# Đặc tả nghiệp vụ – Zentrix Affiliate

> **Bổ sung 24/12/2026**, Product Owner đã chốt: hoa hồng chờ đối soát (mục 4.6), chuyển nhánh và thay F0 (mục 2), giới hạn duyệt của vận hành viên và hàng đợi chi trả (mục 6), tài khoản của sàn (mục 1), KYC và ví bị cấm vận (mục 8). Các quy tắc này có nhãn **(24/12)**.

> **Bổ sung 26/12/2026**, chủ sản phẩm đã chốt: **bỏ mã giới thiệu**. Ai là F0, F1, F2 và ai thuộc ai chỉ lấy từ dữ liệu của sàn (mục 1, 2, 7). Quy tắc "chuyển nhánh" và "thay F0" do Admin làm của ngày 24/12 được thay bằng thay đổi do sàn báo.

> **Bổ sung 30/12/2026**, chủ sản phẩm đã chốt: **một sàn có nhiều F0**, mỗi F0 một cây riêng; lệnh của khách chưa thuộc ai thì **chờ**, chia khi sàn xếp nhánh (mục 1, 2). Các quy tắc này có nhãn **(30/12)**.

> **Bổ sung 31/12/2026**, theo yêu cầu của chủ sản phẩm: tiền sàn trả phải được **Admin duyệt** rồi mới giải ngân cho F0, F1, F2 (mục 4.6). Ghi nhận tiền về và duyệt là hai bước riêng.

> **Bổ sung 02/01/2027**, chủ sản phẩm đã chốt: **phí Zentrix theo lot** trừ vào tiền sàn trả trước khi chia cho F0, F1, F2 (mục 4.7). Chỉ Admin của Zentrix thấy phí này.

> **Ghi chú:** Các quy tắc có nhãn **(mới)** được bổ sung ngày 24/10/2026, cần Product Owner xác nhận trước khi code.

**Thuật ngữ**

- **Sàn:** sàn forex (Exness, XM…). Mỗi sàn có cây đại lý và giao kèo riêng.
- **Tài khoản giao dịch:** tài khoản MT4/MT5 của trader trên sàn. **(mới)** Một trader có thể có nhiều tài khoản trên cùng một sàn; hoa hồng của mọi tài khoản đều tính cho trader đó.
- **Lot:** đơn vị khối lượng giao dịch forex. "Volume" trong tài liệu này tính bằng lot.
- **Số sàn trả:** số tiền sàn trả cho đại lý (IB) khi trader giao dịch, thường tính theo lot (ví dụ 8 USD/lot).
- **Hoa hồng để chia (P):** **(02/01)** số sàn trả trừ phí Zentrix theo lot (mục 4.7). Sàn không có mức phí thì P bằng số sàn trả. F0, F1, F2 chia nhau khoản này.
- **Giờ đóng lệnh:** thời điểm lệnh được đóng trên sàn. **Chỉ khi đóng lệnh mới chốt rebate**, nên mọi mốc thời gian đều so theo giờ đóng lệnh (không phải giờ mở lệnh, cũng không phải lúc sàn gửi dữ liệu hay trả tiền về).

---

## 1. Vai trò và quyền xem

Nguyên tắc: **giấu tuyến trên, minh bạch tuyến dưới.** **(26/12)** Ngoại lệ: F1 được xem hoa hồng để chia (P) và mức R1 của chính mình (xem bảng "Mỗi người thấy gì trên một lệnh").

| Vai trò | Là ai         | Được xem gì                                          | Được làm gì                  |
| :------ | :------------ | :--------------------------------------------------- | :--------------------------- |
| **F0**  | Tổng đại lý   | Toàn bộ cây F0 → F1 → F2, thống kê toàn hệ thống     | Đặt % chia cho từng F1       |
| **F1**  | Đại lý cấp 1  | Chỉ nhánh của mình (F1 → F2), cùng P và R1 của các lệnh đó. Không có dòng nào ghi phần của F0 | Đặt % chia cho các F2        |
| **F2**  | Trader        | Không xem cây. Chỉ thấy volume (lot) và lịch sử của mình   | **(26/12)** Rút tiền; không nhập mã, không tự chọn tuyến |

**(24/12) Tài khoản của sàn (`TENANT`)** dùng trang quản trị, chỉ xem dữ liệu của sàn mình và gửi sao kê. Sao kê sàn gửi phải được `SUPER_ADMIN` duyệt mới cộng tiền. Tài khoản này không duyệt lệnh rút, không khóa ví, không sửa dữ liệu nào khác.

**(26/12) Mỗi người thấy gì trên một lệnh.** Mọi màn đặt **số tiền của chính người xem lên đầu**. Ví dụ P = 100 USD, R1 = 70%, R2 = 40%:

| Người xem | Số chính      | Phần giải thích đi kèm                                                               | Không bao giờ hiện                          |
| :-------- | :------------ | :----------------------------------------------------------------------------------- | :------------------------------------------ |
| **F0**    | Bạn giữ 30    | Hoa hồng để chia 100, nhánh nhận 70% = 70, F1 giữ 42, trader nhận 40% phần của nhánh = 28     |                                             |
| **F1**    | Bạn giữ 42    | Hoa hồng để chia 100, nhánh nhận 70% = 70, trader nhận 40% phần của nhánh = 28                | Dòng ghi phần của F0                        |
| **F2**    | Bạn nhận 28   | Số lot, USD mỗi lot                                                                  | Phần trăm, P, phần của F1 hoặc F0           |

- **(02/01)** P là hoa hồng **để chia**, tức số sàn trả sau phí Zentrix (mục 4.7). Cổng thành viên không gọi P là "sàn trả" và không nhắc tới phí.
- Phần trăm luôn ghi rõ tính trên số nào: R1 trên **hoa hồng để chia**, R2 trên **phần của nhánh**.
- Mỗi lệnh ghi rõ tiền đang **Chờ đối soát**, **Đã vào ví** hay **Đã thu hồi**. Không gọi tiền Chờ đối soát là đã nhận.
- Người từng được chia tiền của một lệnh luôn xem lại được lệnh đó, kể cả khi tuyến đã đổi hoặc F0 đã được thay. Lệnh hiện theo cách chia lúc đó. **(31/12)** Người lên cấp vẫn xem lệnh cũ theo vai lúc đó: F2 lên F1 hoặc F0 không thấy phần của tuyến trên cũ.
- **(31/12)** F1 đổi F0 thì F0 mới không thấy gì của thời F0 cũ: lệnh, lot, hoa hồng của F1 và F2 đều chỉ tính từ các lệnh chia cho chính F0 đó. F1 cũng không thấy lệnh đã chia cho một F0 khác khi lệnh đó không có phần của mình.
- **(31/12)** Lệnh đang chờ xếp nhánh chỉ trader của nó và quản trị viên thấy.
- Volume và danh sách lệnh của nhánh hiện tại chỉ gồm lệnh F2 đóng **từ lúc liên kết**. **(26/12)** Lệnh đã chia cho F1 cũ thì F1 mới không thấy, kể cả khi sàn báo đổi tuyến trễ.
- **(26/12)** Thành viên chưa từng đăng nhập có nhãn "Chưa đăng nhập" trong danh sách của F0 và F1; tiền của họ vẫn hiện.

---

## 2. Cây đại lý

**(26/12) Cây có tối đa 3 tầng và do dữ liệu của sàn quyết định.** Không có mã giới thiệu: không ai nhập, xem hay chia sẻ mã.

1. **F0**: sàn báo ai là F0. **(30/12)** Một sàn có **nhiều F0**, mỗi F0 một cây riêng.
2. **F1**: sàn báo F1 thuộc F0 nào.
3. **F2**: sàn báo F2 thuộc F1 nào. F2 đứng thẳng dưới một F0 là khách **không có đại lý** của F0 đó.

Định dạng dữ liệu, mốc hiệu lực và các lý do chưa áp dụng được: [`broker-data-contract.md`](./broker-data-contract.md) mục 4.1.

**Quy tắc:**

- Mỗi F2 chỉ thuộc **một F1**, mỗi F1 chỉ thuộc **một F0**. Không ai đứng dưới F2.
- **(26/12)** Thành viên và Admin **không tự đặt hay đổi tuyến được**. Muốn đổi thì đổi ở sàn.
- **(26/12) Sàn báo thay đổi thì Zentrix tự áp dụng**, không cần Admin duyệt:
  - Mỗi lệnh chia theo **cây tại giờ đóng lệnh**: lệnh đóng trước lúc đổi vẫn thuộc tuyến cũ, dù dữ liệu về sau. Lệnh đã chia không chia lại.
  - **F2 đổi F1:** F2 được báo tuyến đã cập nhật và mức nhận tăng hay giảm.
  - **(30/12) F1 đổi F0:** các F2 đi theo. R1 với F0 cũ kết thúc, F0 mới tự đặt R1. F0 cũ vẫn giữ và rút được phần đã nhận.
  - **(30/12) F0 thôi làm F0:** chỉ khi không còn F1 nào bên dưới.
  - **F1 không còn là F1:** R1 và R2 của người đó kết thúc. Các F2 dưới họ chưa thuộc ai cho đến khi sàn báo tuyến mới.
  - Tuyến trên nhận **một** thông báo với số thành viên mới. Không ai được cho biết tuyến trên của mình là ai.
- **(26/12) Người chưa từng đăng nhập Zentrix vẫn được chia tiền** như mọi người. Phần của họ nằm chờ trong ví đến khi họ đăng nhập lần đầu.
- **(26/12)** Dữ liệu sàn chưa áp dụng được (ví dụ chưa báo F1 của một F2) thì vị trí đang lưu giữ nguyên, lệnh vẫn chia theo vị trí đó, và Admin thấy lý do ở trang của sàn.
- **(30/12) F0 chỉ thấy cây, lệnh và số liệu của mình**, không thấy F0 khác của cùng sàn.
- **(30/12) Khách chưa thuộc ai:** lệnh **chờ**, chưa ghi tiền cho ai và chưa tính vào công nợ của sàn. Khi sàn xếp nhánh, lệnh được chia theo tuyến và tỷ lệ tại lúc khách vào nhánh. Trong lúc chờ chỉ khách và Admin thấy lệnh.
- **(24/12) Khóa thành viên:** Admin khóa kèm lý do. Thành viên bị khóa không đăng nhập và không rút được, nhưng vẫn được ghi nhận hoa hồng. Không khóa F0 được.
- **(mới)** Quan hệ tính **riêng từng sàn**. Cùng một người có thể là F2 của anh A ở Exness và là F2 của chị B ở XM.

**Trạng thái của F2:**

- **(30/12) Chưa thuộc ai:** sàn chưa báo tuyến. Lệnh chờ.
- **(30/12) Không có đại lý:** sàn báo F2 đứng thẳng dưới một F0. F0 đó giữ 100% hoa hồng sàn.
- **Đã liên kết:** sàn đã báo F1. Giao dịch được chia hoa hồng theo mốc sàn báo (`tier_since`).
- **(30/12)** Lệnh của **tài khoản chưa xác định được chủ** cũng chờ. **(26/12)** Nếu sàn đã báo khách của tài khoản đó thì tài khoản được gán cho khách ngay khi có lệnh, dù khách chưa đăng nhập.

**(mới) "Từ lúc liên kết" so theo giờ đóng lệnh.**

> Ví dụ 1: F2 đóng lệnh lúc 9:00, sàn ghi nhận F2 thuộc F1 từ 9:30, dữ liệu lệnh về lúc 11:00.
> **(30/12)** Lệnh đóng **trước** khi F2 có tuyến đầu tiên → chờ, rồi chia như thể đóng lúc 9:30. Nếu trước đó F2 đã thuộc tuyến khác thì chia theo tuyến khi đó.
>
> Ví dụ 2: F2 mở lệnh lúc 8:00, thuộc F1 từ 9:30, đóng lệnh lúc 10:00.
> Lệnh đóng **sau** khi liên kết → **có** chia hoa hồng.

---

## 3. Giao kèo % hoa hồng

- F0 đặt **% cho F1** (gọi là **R1**): F1 được bao nhiêu % trên **hoa hồng để chia (P)**.
- F1 đặt **% cho F2** (gọi là **R2**): F2 được bao nhiêu % trên **phần F1 nhận được**, không phải trên P.
- Giao kèo đặt **riêng cho từng sàn**.

**Quy tắc:**

- % nằm trong khoảng **0% đến 100%**. **(mới)** Tối đa 2 chữ số thập phân, ví dụ 33.25%.
- **(mới)** F1 đặt **một mức % chung** cho tất cả F2 của mình, không đặt riêng từng người.
- Vì R2 tính trên phần của F1, F1 chỉ chia đi tiền của chính mình nên **không bao giờ bị âm**. R1 và R2 đặt độc lập, không ràng buộc nhau.
- Lưu ý: khi F0 hạ R1, phần F1 nhận giảm nên **tiền của F2 cũng giảm theo**, dù R2 không đổi.

  > Ví dụ: P = 1,000 USD, R2 = 40%. F0 hạ R1 từ 70% xuống 50%.
  > → F2 nhận từ 1,000 × 70% × 40% = **280** giảm còn 1,000 × 50% × 40% = **200**.

- **(26/12) Chưa đặt mức nào thì tính là 0%.** Chưa có R1: F0 giữ 100%, F1 và F2 không có gì. Chưa có R2: F1 giữ cả phần của nhánh. Người bị ảnh hưởng thấy cảnh báo trên cổng thành viên.
- **(26/12) Báo cho F2:** khi mức F2 thật sự nhận (R1 × R2) thay đổi vì R1, R2 hoặc sàn đổi tuyến, F2 được báo mức nhận **tăng** hay **giảm** và áp dụng từ lúc nào. Thông báo không nêu phần trăm và không nêu ai đổi.

**Khi nào % mới có hiệu lực?**

Nguyên tắc: **chỉ khi đóng lệnh mới chốt rebate.** Mỗi lệnh tính theo mức % **đang áp dụng tại giờ đóng lệnh**.

- Áp dụng **ngay** cho các lệnh **đóng sau** lúc lưu.
- **Không** tính lại các lệnh đã đóng trước đó.
- Giờ **mở lệnh** không ảnh hưởng: lệnh mở trước lúc đổi nhưng đóng sau lúc đổi thì tính **% mới**.
- Giờ **tiền sàn về** không ảnh hưởng: lệnh đóng trước lúc đổi nhưng tiền về sau lúc đổi thì vẫn tính **% cũ**.
- Mỗi lần đổi %, hệ thống lưu lại mức cũ kèm khoảng thời gian áp dụng, để khi tiền về tra đúng mức % tại giờ đóng lệnh.

  > **Ví dụ:** R2 đổi từ 50% xuống 30% lúc 10:00.
  >
  > | Lệnh | Mở lệnh | Đóng lệnh | Tiền sàn về | Tính theo |
  > | :--- | :------ | :-------- | :---------- | :-------- |
  > | A    | 8:00    | 9:00      | 15:00       | **50%** (đóng trước lúc đổi, dù tiền về sau) |
  > | B    | 8:00    | 11:00     | 15:00       | **30%** (đóng sau lúc đổi, dù mở trước)      |
  > | C    | 10:30   | 11:00     | hôm sau     | **30%** (mở và đóng đều sau lúc đổi)         |

---

## 4. Cách chia tiền

### 4.1. Công thức

Với mỗi lệnh của F2 mà hoa hồng để chia là **P** (số sàn trả, trừ phí Zentrix ở mục 4.7 nếu có):

Chia theo **2 bước**, như chia bánh: F0 cắt cho F1 một phần, rồi F1 cắt tiếp phần của mình cho F2.

1. **F0 chia cho F1:** phần của F1 = **P × R1**. F0 giữ phần còn lại.
2. **F1 chia cho F2:** F2 nhận **R2 của phần F1**. F1 giữ phần còn lại.

| Ai nhận | Công thức              | Ý nghĩa                                  |
| :------ | :--------------------- | :--------------------------------------- |
| **F0**  | P × (100% − R1)        | Phần F0 giữ lại                          |
| **F1**  | P × R1 × (100% − R2)   | Phần F1 còn lại sau khi chia cho F2      |
| **F2**  | P × R1 × R2            | R2 của phần F1 được nhận                 |

Cộng 3 phần luôn bằng đúng P.

> **Ví dụ:** F2 giao dịch 125 lot, sàn trả 8 USD/lot → P = 1,000 USD. R1 = 70%, R2 = 40%
>
> - Bước 1: F0 giao cho F1 1,000 × 70% = 700, F0 giữ 1,000 − 700 = 300
> - Bước 2: F1 chia cho F2 700 × 40% = 280, F1 giữ 700 − 280 = 420
>
> **Kết quả:** F0 = **300 USD**, F1 = **420 USD**, F2 = **280 USD**
> Kiểm tra: 300 + 420 + 280 = 1,000 ✅

### 4.2. (mới) F1 hoặc F0 tự giao dịch

- **F1 tự giao dịch:** F1 nhận **P × R1**, F0 giữ phần còn lại (coi F1 như trader trực tiếp của F0).
- **F0 tự giao dịch:** F0 giữ **100%**.

### 4.3. (mới) Đơn vị tiền

- Hoa hồng tính bằng **USD**, theo số sàn báo.
- Nếu trader dùng **tài khoản cent (USC)**, đổi sang USD trước khi chia (100 USC = 1 USD).
- Khi rút, quy đổi **1 USD = 1 USDT** (xem mục 6).

### 4.4. (mới) Làm tròn

Mục tiêu: cộng 3 phần luôn khớp P, không lệch một xu nào.

1. Tính và lưu **6 chữ số thập phân**.
2. Phần của F1 (trước khi chia cho F2) = P × R1, **làm tròn xuống**. F0 nhận phần còn lại của P.
3. Phần của F2 = phần của F1 × R2, **làm tròn xuống**. F1 nhận phần còn lại của mình.

Người chia (F0, F1) nhận phần lẻ dư, nên tổng luôn khớp.

> **Ví dụ:** P = 0.123457 USD, R1 = 70%, R2 = 33%
>
> - Bước 1: F0 giao cho F1 0.123457 × 70% = 0.0864199 → 0.086419, F0 giữ 0.123457 − 0.086419 = 0.037038
> - Bước 2: F1 chia cho F2 0.086419 × 33% = 0.02851827 → 0.028518, F1 giữ 0.086419 − 0.028518 = 0.057901
>
> **Kết quả:** F0 = **0.037038**, F1 = **0.057901**, F2 = **0.028518**
> Kiểm tra: 0.037038 + 0.057901 + 0.028518 = 0.123457 ✅

### 4.5. (mới) Khi sàn thu hồi hoa hồng đã trả

Sàn forex có thể **thu hồi hoa hồng** của lệnh đã trả trước đó, ví dụ lệnh giữ dưới vài phút (scalping) vi phạm điều kiện IB, hoặc tài khoản bị phát hiện gian lận. Khi đó:

1. **Trừ cả 3 người (F0, F1, F2)**, theo đúng **tỷ lệ đã chia lúc đầu**.
   - Dùng **% tại thời điểm lệnh gốc**, không dùng % hiện tại (dù sau đó % đã đổi).
   - Sàn trừ một phần → mỗi người bị trừ phần tương ứng, làm tròn như mục 4.4.
2. **(24/12)** Hoa hồng của lệnh đó còn **Chờ đối soát** thì trừ vào Chờ đối soát. Đã giải ngân rồi thì trừ vào số dư **Khả dụng**. Khả dụng **có thể thành số âm** nếu user đã rút hết.
3. Khi số dư Khả dụng **âm**:
   - User **không rút tiền được**.
   - Hoa hồng mới về sẽ **bù vào phần âm trước**, dương lại thì mới rút được.
4. **Không động vào** tiền Đang xử lý của lệnh rút đang chạy.

> **Ví dụ:** lệnh gốc P = 1,000 USD, lúc đó R1 = 70%, R2 = 40% → đã chia F0 = 300, F1 = 420, F2 = 280.
> Sau đó F1 đổi R2 lên 50%, rồi sàn báo thu hồi **200 USD** của lệnh này.
>
> - Vẫn dùng % lúc đầu (70% / 40%), **không** dùng 50%.
> - Phần của F1 bị thu: 200 × 70% = 140, phần của F2 trong đó: 140 × 40% = 56
> - **Bị trừ:** F0 = 200 − 140 = **60**, F1 = 140 − 56 = **84**, F2 = **56**
> - Nếu F2 đang có Khả dụng = 50 → còn **−6**. F2 không rút được cho tới khi có thêm ít nhất 6 USD hoa hồng mới.

### 4.6. (24/12) Chờ đối soát và giải ngân

Hoa hồng mới **chưa rút được ngay**, vì sàn chưa chắc đã trả tiền cho Zentrix.

1. Lệnh đóng → phần của mỗi người vào số dư **Chờ đối soát**.
2. `SUPER_ADMIN` tạo **kỳ đối soát** cho một sàn **bất kỳ lúc nào**, một ngày có thể nhiều kỳ **(02/01)**. Kỳ gom mọi lệnh và khoản thu hồi chưa thuộc kỳ nào, đã đóng tới lúc tạo, hoặc tới hết một ngày (UTC) đã qua nếu admin chọn ngày. Mỗi kỳ được lưu lại kèm giờ chốt, và mọi thao tác có ghi nhật ký. Số sàn phải trả = tổng hoa hồng − tổng thu hồi của kỳ.
3. Admin ghi từng lần sàn chuyển tiền, kèm mã giao dịch ngân hàng. Mỗi mã chỉ ghi được một lần.
4. **(31/12)** Đủ tiền → `SUPER_ADMIN` bấm **Duyệt và giải ngân** (trừ sàn realtime, xem bên dưới), toàn bộ hoa hồng của kỳ chuyển từ **Chờ đối soát** sang **Khả dụng**. Chưa duyệt hoặc trả thiếu thì chưa ai được giải ngân.
5. **(31/12)** Khoản ghi nhầm hủy được khi kỳ chưa giải ngân, có ghi nhật ký. Sàn chuyển nhiều hơn số còn phải trả thì Admin xác nhận, phần dư được ghi có cho kỳ sau.

**(01/01) Tự động đối soát.** Sàn trả bằng **USDT BEP-20** về ví treasury của Zentrix, từ ví đã đăng ký cho sàn đó. Hệ thống đọc chain, chờ đủ 15 block rồi tự ghi khoản trả vào kỳ đang mở, kỳ cũ trước. Phần dư chờ kỳ sau.

`SUPER_ADMIN` chọn cách đối soát cho từng sàn:

| Cách | Tạo kỳ | Giải ngân |
| :--- | :--- | :--- |
| **Thủ công** (mặc định) | Admin tạo | Admin duyệt |
| **Hằng ngày / tuần / tháng** | Tự tạo lúc 04:00 UTC sau khi ngày, tuần (thứ Hai đến Chủ nhật) hoặc tháng UTC kết thúc | Admin duyệt |
| **Realtime** | Tự tạo ngay khi USDT đã nhận đủ trả cho các lệnh cũ nhất | **Tự giải ngân**, không cần duyệt |

- Realtime chỉ giải ngân phần đã có tiền: lệnh cũ trước, lệnh chưa đủ tiền thì chờ. Sàn **chưa trả thì không ai rút được**, mọi cách đều như vậy.
- Sàn trả trước thì lệnh mới được giải ngân theo lượt, cách nhau ít nhất 5 phút. Tiền vừa về thì xử lý ngay.
- Khoản admin nhập tay luôn cần admin duyệt, kể cả với sàn realtime.
- Sao kê của ngày nào lệch với lệnh đã ghi thì kỳ có ngày đó **không giải ngân được**. Realtime tự dừng. Admin sửa dữ liệu, hoặc duyệt kèm lý do (có ghi nhật ký).
- Realtime giải ngân lệnh trong ngày **trước khi** có sao kê. Số giải ngân không bao giờ vượt số sàn đã trả; sai lệch phát hiện sau được thu hồi như mục 4.5.
- USDT từ ví lạ không tính cho sàn nào cho tới khi admin gán ví hoặc bỏ qua.
- Thành viên của sàn realtime nhận tối đa một thông báo giải ngân mỗi ngày (UTC).

> **Ví dụ realtime:** ba lệnh 1,000 đóng lúc 9h, 10h, 11h. Sàn chuyển 2,500 USDT → lệnh 9h và 10h vào **Khả dụng** ngay, 500 chờ. Sàn chuyển thêm 500 → lệnh 11h vào **Khả dụng**.

- Lệnh về trễ sau khi đã tạo kỳ thì thuộc **kỳ sau**.
- Kỳ có tổng bằng 0 hoặc âm thì chưa tạo được, chờ gộp với kỳ sau.
- Thu hồi lệnh chưa giải ngân làm giảm số sàn phải trả của đúng kỳ đó. Thu hồi lệnh đã giải ngân được cấn trừ vào kỳ sau.
- Sàn đã trả một phần rồi mới thu hồi, làm số đã trả **vượt** số phải trả: phần dư được ghi có cho sàn và tự trừ vào kỳ sau.
- Hoa hồng ghi nhận trước 24/12/2026 đã nằm ở Khả dụng và giữ nguyên, nhưng vẫn được tính vào số sàn phải trả của kỳ đầu tiên.

> **Ví dụ:** ngày 10/10 lệnh P = 1,000 chia F0 = 300, F1 = 420, F2 = 280, cả ba ở **Chờ đối soát**.
> Ngày 12/10 sàn thu hồi 200 của lệnh này → Chờ đối soát còn 240 / 336 / 224, sàn chỉ còn phải trả 800.
> Ngày 15/10 sàn trả 500 → chưa giải ngân. Ngày 16/10 trả nốt 300 → Admin duyệt → cả ba khoản chuyển sang **Khả dụng**.

### 4.7. (02/01) Phí Zentrix theo lot

Zentrix thu phí trên khối lượng, trừ vào tiền sàn trả **trước khi** chia cho F0, F1, F2.

- **Phí của một lệnh = số lot × mức phí USD/lot**, làm tròn xuống 6 chữ số. Hoa hồng để chia: **P = số sàn trả − phí**.
- `SUPER_ADMIN` đặt mức phí **theo từng sàn và từng symbol**. Symbol chưa có mức riêng thì dùng **mức mặc định** (`*`) của sàn. Chưa đặt gì thì phí là 0. Đặt mức riêng bằng 0 là miễn phí symbol đó. Symbol so khớp đúng tên sàn gửi, không phân biệt hoa thường: `XAUUSD` và `XAUUSDm` là hai symbol.
- Mức phí tính theo **giờ đóng lệnh**, như R1 và R2. Không đặt lùi ngày được: mức mới chỉ áp dụng cho lệnh đóng sau lúc lưu; lệnh đã đóng giữ mức cũ, kể cả khi tiền sàn về sau.
- Phí **không vượt quá** số sàn trả cho lệnh đó. Khi phí bằng cả số sàn trả thì F0, F1, F2 không có gì từ lệnh này.
- Tài khoản cent: 1 lot cent tính là 0.01 lot.
- Số **sàn phải trả không đổi**: kỳ đối soát vẫn tính theo số sàn báo. Khi kỳ được giải ngân (duyệt tay hoặc realtime), phí của kỳ vào **ví Zentrix** cùng lúc hoa hồng vào Khả dụng. Trước đó phí cũng là **chờ đối soát**.
- **Thu hồi:** Zentrix hoàn phí theo đúng tỷ lệ bị thu hồi, phần còn lại trừ vào F0, F1, F2 như mục 4.5. Lệnh chưa giải ngân thì trừ vào phí đang chờ; đã giải ngân thì trừ ngay vào ví Zentrix. Ví Zentrix có thể âm.
- **Ví Zentrix** là số dư trong hệ thống. Tiền thật vẫn ở ví treasury cho tới khi người giữ khóa chuyển sang ví riêng của Zentrix; `SUPER_ADMIN` ghi lại lần chuyển kèm mã giao dịch thì số dư giảm. Không ghi được quá số dư. Ghi nhầm thì hủy được, kèm lý do.
- **Chỉ `SUPER_ADMIN` của Zentrix thấy phí.** F0, F1, F2 và tài khoản của sàn không thấy phí ở bất kỳ màn hình hay API nào.

> **Ví dụ:** XAUUSD phí 1 USD/lot. F2 giao dịch 125 lot, sàn trả 1,000. R1 = 70%, R2 = 40%.
>
> - Phí Zentrix = 125 × 1 = **125**, P = 1,000 − 125 = **875**.
> - F1 và F2 nhận 875 × 70% = 612.5, F0 giữ **262.5**. F2 nhận 612.5 × 40% = **245**, F1 giữ **367.5**.
> - Kiểm tra: 125 + 262.5 + 367.5 + 245 = 1,000 ✅
> - Sàn thu hồi 200: Zentrix hoàn **25**, còn 175 chia ra F0 = **52.5**, F1 = **73.5**, F2 = **49**.

---

## 5. Đăng ký ví rút tiền (xác thực bằng OTP email)

- Chỉ hỗ trợ ví **EVM (địa chỉ `0x...`)** trên mạng **BNB Smart Chain (BEP-20)**.
- Chỉ ví ở trạng thái **ACTIVE** mới rút tiền được.

**Các bước:**

1. User nhập địa chỉ ví `0x...` → ví chuyển sang **PENDING_OTP**.
2. Hệ thống gửi OTP qua email. OTP có hiệu lực **15 phút**.
3. User nhập đúng OTP → ví chuyển sang **ACTIVE**.
4. Nhập sai **quá 5 lần** → OTP bị hủy, phải xin mã mới.

**(mới) Giới hạn OTP**, tính chung mọi địa chỉ ví của một user trên một sàn:

- Hai mã cách nhau ít nhất **1 phút**, tối đa **10 mã trong 24 giờ**.
- Nhập sai tổng cộng **10 lần trong 24 giờ** → không xin mã và không xác thực được nữa cho tới khi các lần sai cũ quá 24 giờ.
- Ví đã ACTIVE vẫn dùng và rút tiền bình thường, kể cả khi xin mã lại cho chính ví đó.
- Chỉ chính user làm được các bước này, admin không làm thay.

**(24/12) Đổi và gỡ ví:**

- Người đã từng xác thực một ví mà xác thực thêm **địa chỉ khác** thì địa chỉ mới dùng được **sau 24 giờ**. Ví đầu tiên dùng được ngay. Ví cũ vẫn dùng bình thường trong lúc chờ.
- Mỗi lần thêm hoặc gỡ ví đều gửi email, không tắt được.
- User tự gỡ ví được, trừ khi còn lệnh rút về ví đó đang chạy.
- OTP gửi tới email mà sàn đang xác nhận cho user. Khi email này đổi, địa chỉ cũ nhận được thông báo.

---

## 6. Rút tiền

**Mỗi user có 4 loại số dư:**

- **(24/12) Chờ đối soát (Held):** hoa hồng đã ghi nhận, chờ sàn trả tiền (mục 4.6). Không rút được.
- **Khả dụng (Available):** số tiền có thể rút.
- **Đang xử lý (Pending):** số tiền đang trong lệnh rút chưa xong.
- **Đã rút (Total Withdrawn):** tổng số tiền đã rút thành công từ trước đến nay.

**Đồng rút và phí:**

- **(mới)** Hoa hồng tính bằng USD nhưng rút ra bằng **USDT** trên BNB Chain (BEP-20), quy đổi **1 USD = 1 USDT**.
- Phí cố định **0.2 USDT**, trừ vào số tiền rút. User thực nhận = số tiền rút − 0.2.
- **(mới)** Phí gas thực tế cao hay thấp hơn 0.2 USDT thì **nền tảng** chịu hoặc hưởng phần chênh lệch. User không bị ảnh hưởng.
- Rút tối thiểu **10 USDT**.
- **(mới)** Rút tối đa mỗi lệnh = số **nhỏ hơn** giữa cấu hình ví (`WITHDRAWAL_MAX_AMOUNT`) và hạn mức đang có hiệu lực của vault trên chain. Lệnh vượt mức bị từ chối ngay, không giữ tiền.

**Vòng đời một lệnh rút W:**

| Bước                    | Điều kiện / Sự kiện                                                       | Số dư thay đổi                          |
| :---------------------- | :------------------------------------------------------------------------ | :-------------------------------------- |
| 1. Tạo lệnh             | W ≤ Khả dụng, ví đang ACTIVE, Khả dụng không âm                           | Khả dụng − W, Đang xử lý + W            |
| 1b. Chờ duyệt           | **(mới)** W + các lệnh khác trong 24 giờ qua > ngưỡng duyệt (mặc định **100 USDT**, `0` = tắt) | Không đổi (vẫn Đang xử lý)              |
| 2. Đã gửi lên chain     | Giao dịch được gửi đi, có txHash                                          | Không đổi (vẫn Đang xử lý)              |
| 3. Thành công           | **(mới)** Giao dịch được xác nhận trên chain, đủ **15 block**             | Đang xử lý − W, Đã rút + W              |
| 4. Thất bại             | **(mới)** Chỉ khi **chắc chắn** tiền chưa đi (xem bên dưới)               | Đang xử lý − W, Khả dụng + W (hoàn lại) |

**(mới) Duyệt lệnh lớn.**

- Ngưỡng tính theo **tổng của user trên sàn đó trong 24 giờ qua**, gồm cả lệnh tự động, để chia nhỏ lệnh không tránh được duyệt. Không cộng lệnh thất bại và lệnh Admin đã duyệt.
- Lệnh chờ duyệt đã giữ tiền nhưng **chưa gửi đi đâu**. Admin duyệt thì lệnh mới được gửi, và chỉ gửi **một lần**. Admin từ chối (phải có lý do) thì hoàn đủ tiền.
- **(24/12)** Vận hành viên (`OPERATOR`) chỉ duyệt được lệnh tới **500 USDT** (`OPERATOR_APPROVAL_MAX`). Lệnh lớn hơn cần `SUPER_ADMIN`.
- **(24/12)** User tự hủy được lệnh của mình khi còn chờ duyệt, tiền hoàn đủ về Khả dụng.
- Lúc duyệt kiểm tra lại: hạn mức hiện tại, tính năng rút tiền đang bật, thành viên, user và sàn đều đang hoạt động, ví không bị khóa, Khả dụng không âm. Không đạt thì chưa duyệt được, nhưng vẫn từ chối được.
- Chỉ `SUPER_ADMIN` được làm thay thành viên (tạo lệnh rút, đặt rút tự động, đặt R1/R2), có ghi nhật ký. Admin đã tạo lệnh rút thay thành viên, hoặc là người lưu cài đặt rút tự động đã sinh ra lệnh, thì **không được tự duyệt** lệnh đó.
- Khác với "chưa rõ kết quả" bên dưới: loại đó có thể tiền **đã** đi.

**(24/12) Xếp hàng chi trả.** Khi vault không đủ tiền, đang tạm dừng, hoặc đã chạm hạn mức chi trong ngày, lệnh **không bị hoàn** mà nằm trong hàng đợi, chưa ký gì. Lệnh vào trước được trả trước. Chạm hạn mức ngày thì chạy tiếp sau 00:00 UTC. Quá **72 giờ** vẫn chưa trả được thì hoàn tiền. User thấy lý do và lần thử kế tiếp.

**(mới) Khóa ví.** Admin khóa ví kèm lý do. Ví khóa không tạo được lệnh rút mới (kể cả tự động) và không duyệt được lệnh đang chờ, nhưng vẫn nhận hoa hồng và thu hồi. Lệnh đã gửi đi chạy tiếp bình thường.

**(mới) Điều chỉnh số dư.** Chỉ `SUPER_ADMIN`, phải có lý do, mỗi lần một dòng sổ cái. Điều chỉnh trừ không được làm Khả dụng âm.

**(mới) Tự động rút.** User đặt ngưỡng; khi Khả dụng đạt ngưỡng và không có lệnh nào đang chạy, hệ thống tạo lệnh với số tiền = Khả dụng, tối đa bằng hạn mức mỗi lệnh.

- Qua đúng các kiểm tra của lệnh tay, gồm cả ngưỡng duyệt. Tối đa **một lệnh tự động mỗi người mỗi ngày (UTC)**.
- Lỗi thì lưu lý do cho user xem, không thử lại trong ngày, trừ khi user lưu lại cài đặt.
- Tắt mặc định cho toàn hệ thống (cờ `auto_withdraw`).

**(mới) Chỉ hoàn tiền khi chắc chắn tiền chưa đi.**

Có txHash **chưa** có nghĩa là thành công, và mất kết nối **chưa** có nghĩa là thất bại. Giao dịch có thể vẫn thành công vài phút sau. Nếu đã lỡ hoàn tiền thì user nhận tiền **2 lần**.

- ✅ **Được hoàn tiền** khi:
  - Lỗi xảy ra **trước khi** ký giao dịch (chưa có txHash).
  - Chain xác nhận giao dịch **thất bại** (BscScan báo *Fail*), và vault xác nhận chưa trả lệnh này.
  - **(mới)** Giao dịch đã **quá hạn chót** (1 giờ sau khi ký) và vault xác nhận chưa trả lệnh này. Hệ thống tự hoàn tiền.
  - **(mới)** "Vault" là vault đã ký cho lệnh, kể cả khi hệ thống đã đổi sang vault khác. Không biết vault đó, hoặc vault ở chain khác, thì không tự hoàn tiền mà chuyển Admin kiểm tra.
- ⛔ **Không được hoàn tiền** khi chưa rõ kết quả: hết thời gian chờ, mất kết nối, chưa thấy giao dịch trên chain, **(mới)** node báo từ chối giao dịch đã ký…
  - Lệnh giữ nguyên **Đang xử lý**, hệ thống tự kiểm tra lại theo txHash.
  - Sau **2 giờ** vẫn chưa rõ → chuyển cho Admin kiểm tra thủ công rồi mới quyết định thành công hay hoàn tiền.
  - **(mới)** Khi Admin xác nhận thành công, hệ thống kiểm tra mã giao dịch: phải thành công trên chain và trả đúng lệnh này, đúng ví nhận, đúng số tiền; không đúng hoặc không đọc được blockchain thì chặn.
  - **(mới)** Khi Admin hoàn tiền, hệ thống tự kiểm tra blockchain: đã thành công hoặc vẫn có thể thành công thì chặn; không đọc được blockchain cũng chặn.
  - **(mới)** Chỉ `SUPER_ADMIN` được bỏ qua kiểm tra (có ghi nhật ký), và không bao giờ khi kết quả đã rõ (đã trả thì không hoàn, đã thất bại thì không xác nhận) hoặc khi giao dịch vẫn còn có thể thành công.

> **Ví dụ** (giả sử hạn mức mỗi lệnh đủ lớn và lệnh đã được duyệt)**:** rút W = 400 USDT. Ban đầu: Khả dụng = 1,000, Đang xử lý = 0, Đã rút = 500.
>
> - **Tạo lệnh:** Khả dụng = **600**, Đang xử lý = **400**. User sẽ nhận **399.8** USDT.
> - **Nếu thành công:** Đang xử lý = **0**, Đã rút = **900** (500 + 400).
> - **Nếu thất bại:** Đang xử lý = **0**, Khả dụng = **1,000** (được hoàn lại).

---

## 7. Các tình huống cần xử lý

### Tuyến đại lý từ sàn (26/12)

- ✅ **Bình thường:** sàn báo F2 thuộc F1 → liên kết từ mốc sàn báo, không cần ai thao tác.
- ❌ **Từ chối dòng dữ liệu khi:** thiếu tuyến trên của F1, F0 có tuyến trên, khách là tuyến trên của chính mình, hoặc mốc hiệu lực ở tương lai.
- ⚠️ **Trường hợp đặc biệt:**
  - Sàn chưa báo tuyến trên, hoặc tuyến trên sai cấp → giữ vị trí cũ, tự thử lại, Admin thấy trong danh sách cần xử lý.
  - **(30/12)** Sàn đổi vai trò một F0 vẫn còn F1 → giữ F0, chờ sàn chuyển các F1 đi.
  - Báo cáo cũ đến sau báo cáo mới → bỏ qua.
  - Dòng không có `tier` → không đổi gì.
  - Thành viên chưa có đại lý → thấy thông báo tuyến do sàn ghi nhận và liên kết hỗ trợ, không có ô nhập mã.
  - **(30/12)** F2 chưa thuộc ai vẫn giao dịch → lệnh chờ. F2 thẳng dưới F0 → F0 đó giữ 100%.

### Giao kèo %

- ✅ **Bình thường:** % từ 0 đến 100 → lưu và áp dụng ngay.
- ❌ **Báo lỗi khi:**
  - % nhỏ hơn 0 hoặc lớn hơn 100.
  - **(mới)** % có quá 2 chữ số thập phân.
- ⚠️ **Trường hợp đặc biệt:** đổi % khi đang có giao dịch → % mới chỉ áp dụng cho lệnh đóng sau lúc lưu.

### Xác thực ví bằng OTP

- ✅ **Bình thường:** ví `0x...` hợp lệ + OTP đúng → ACTIVE.
- ❌ **Báo lỗi khi:**
  - Địa chỉ ví sai định dạng.
  - Nhập sai OTP quá 5 lần → hủy OTP.
  - **(mới)** Vượt giới hạn OTP ở mục 5 → báo đợi rồi thử lại.
- ⚠️ **Trường hợp đặc biệt:** OTP quá 15 phút → báo *"Mã đã hết hạn, bấm để nhận mã mới"*.

### Rút tiền

- ✅ **Bình thường:** W ≤ Khả dụng và ví ACTIVE → chuyển USDT qua BEP-20.
- ❌ **Báo lỗi khi:**
  - W lớn hơn số dư khả dụng.
  - W nhỏ hơn 10 USDT.
  - Ví chưa ACTIVE.
  - **(mới)** Số dư khả dụng đang âm.
  - **(mới)** W vượt hạn mức mỗi lệnh.
  - **(mới)** Ví đang bị khóa, hoặc tính năng rút tiền đang tắt.
- ⚠️ **Trường hợp đặc biệt:**
  - **(mới)** Tổng 24 giờ (gồm W) lớn hơn ngưỡng duyệt → giữ tiền, chờ Admin duyệt hoặc từ chối.
  - **(mới)** Hai Admin cùng duyệt, hoặc một người duyệt một người từ chối → chỉ thao tác đầu tiên có hiệu lực.
  - **(mới)** Admin duyệt lệnh do chính mình tạo thay thành viên → từ chối, cần Admin khác.
  - User bấm rút 2 lần liên tiếp → khóa bản ghi trong DB, chỉ tạo 1 lệnh.
  - **(mới)** Chain báo giao dịch thất bại, hoặc lỗi trước khi gửi → hoàn lại vào số dư khả dụng.
  - **(mới)** Chưa rõ kết quả (mất kết nối, hết thời gian chờ) → **không hoàn**, giữ Đang xử lý và kiểm tra lại. Quá 2 giờ → Admin xử lý.

### Điều chỉnh từ sàn

- ✅ **Bình thường:** sàn kết toán đúng.
- ❌ **Báo lỗi khi:** sàn gửi dữ liệu sai.
- ⚠️ **Trường hợp đặc biệt:** sàn thu hồi hoa hồng đã trả trước đó → **(mới)** trừ cả F0, F1, F2 theo % lúc lệnh gốc, trừ vào số dư khả dụng (có thể âm). Chi tiết ở mục 4.5.

---

## 8. (24/12) KYC, ví bị cấm vận và hỗ trợ

- **KYC:** user gửi họ tên, ngày sinh (từ 18 tuổi), quốc gia, số giấy tờ và ảnh; Admin duyệt hoặc từ chối kèm lý do. Bị từ chối thì gửi lại được. Khi cờ `kyc_required` bật, chỉ người đã được duyệt mới rút được tiền. Cờ mặc định **tắt**.
- Dữ liệu và ảnh giấy tờ được mã hóa khi lưu. Mỗi lần Admin mở hồ sơ đều ghi nhật ký.
- **Ví bị cấm vận:** khi cấu hình `SANCTIONS_ORACLE_ADDRESS`, địa chỉ nằm trong danh sách cấm vận không đăng ký được, và được kiểm lại trước khi chi. Phát hiện lúc chi thì hoàn tiền và báo Admin. Mặc định **tắt**: oracle công khai của Chainalysis đã ngừng cập nhật danh sách từ 18/03/2026, nên cần chọn một nguồn còn được duy trì trước khi dựa vào kiểm tra này.
- **Hỗ trợ:** user gửi yêu cầu trong ứng dụng, tối đa 5 yêu cầu đang mở; Admin trả lời, user nhận thông báo. Chủ đề: rút tiền, hoa hồng, tài khoản, góp ý / báo lỗi, khác. Góp ý / báo lỗi không tính vào mức 5 yêu cầu; giới hạn riêng là 20 lần trong 24 giờ, dù Admin đã trả lời hay chưa.

## 9. (24/12) Thông báo cho user

User nhận thông báo trong ứng dụng và email khi: hoa hồng được giải ngân, bị thu hồi, tỷ lệ của mình thay đổi, có người vào nhánh, lệnh rút bị từ chối / hoàn / xếp hàng, ví bị khóa hoặc mở, số dư được điều chỉnh, ví nhận tiền thay đổi, tài khoản bị khóa hoặc mở, có kết quả KYC, có trả lời hỗ trợ.

- User tắt được email, trừ các thông báo bảo mật: đổi ví nhận tiền, đổi email, khóa ví, khóa tài khoản.
- Thông báo không bao giờ nêu tên hay tỷ lệ của tuyến trên.
