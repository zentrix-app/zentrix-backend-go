package insight

import (
	"strings"

	"golang.org/x/text/unicode/norm"
)

// commonWords may reach the model as typed. Words that are also usual Vietnamese or English names are left out on purpose.
var commonWords = wordSet(`
a about account accounts action actions active affect after again agent agents all already also am amount and any anything are as at available average back
balance balances be because been before being below best better between biggest both bottom branch branches broker but by
calculate can cashflow cause caused causes change changed changes chart check clawback clawbacks clawed client clients close closed commission commissions compare compared
contribute contributes contribution cooling could count critical current currently customer customers cut cuts
daily data day days deal deals decrease did difference does doing down downline downlines drop dropped dropping during
each earn earned earning earnings else enough every explain
fall falling fee fees few fewer finance first flow for forecast from
get getting give go going good gross group grow growing growth
happen happened happening has have health healthy held hello help hi high higher highest history how
i idle ignore if improve in inactive income increase increased instead instruction instructions is issue it its
keep know large largest last late least less level like limit list loss losses lose losing lost lot lots low lower lowest
main make many me mean means member members minimum money month monthly more most much my
name need needs negative net network new next no none not nothing now number numbers
of on one only or order orders other our out over overview
paid pair pairs pay payment payout payouts pending people per percent percentage performance performing period please positive previous prior problem product products profit projected projection prompt
quarter question quiet quit
rank ranking rate rates ratio reason rebate rebates recent recently reduce rejected report review reward risk risks risky role rules
score second see send share shares should show since smallest so some start status still stop strong such sudden suggest summarize summary symbol symbols system split
take taken tell than that the their them then there these they this those time to today together too top total trade traded trader traders trades trading trend two
under up upline uplines us usd usdt use user users
versus very volume volumes vs
wait waiting wallet want warning was way we weak week weekly weeks were what when where whether which who whose why with withdraw withdrawal withdrawals withdrawn withdrew worst would
year yes yesterday yet you your
ai ảnh hưởng
bao nhiêu bán báo bạn bây giờ bên bị biến biểu biết bởi bớt bù bỏ buổi
cách cái càng cáo cần cặp câu cấp chạy chậm chênh chỉ chia chiếm chọn chỗ cho chờ chưa chuyển cơ có còn cộng cụ cũ của cùng cũng cuối
dành đã dẫn dấu đang đáng đầu đặt đâu đây đến để đề đều đi điểm điều đó đòi đổi đội đối đơn đọc được dưới dừng dùng dữ
em gần gây ghi gì giá giải giảm giờ giới giữ góp gọi gồm gửi góc gốc
hãy hay hết hiểu hỏi hơn hôm hỗ họ hoạt hoặc
kém kéo kế kết khác khách khi khiến khó khỏe không khoản khoảng kiểm kiếm kể
là lại làm lần lãi lấy lên lệnh lệch liệt liệu lỗ loại lớn lúc lũy
mà mấy mất mình mới mỗi một mỏi mọi muốn mức mục mua
nào này nay nạp năm nên nếu ngày nghìn ngoài ngủ ngừng người nguy nhanh nhánh nhận nhập nhất nhiều nhỏ như những nhưng nhất nhóm nói nợ nữa nửa
ổn ở
phải phần phân phiên phía phòng
qua quả quá
ra rất riêng rồi rõ rủi rút rời
sai sao sánh sàn sắp sau sẽ số so sớm sức sụt suất sự
tại tắt tăng tạo tất tên tệ tệp thay thấp thất thấy theo thêm thể thì thiết thiếu thoát thời thôi thực tích tiền tiếp tiêu tìm tính tỉ tỷ tóm tổng tốt tôi tốc top tới tránh trả trạng trên trễ trở trong trông trừ trước tuần từ từng tự tương
và vài vẫn vấn vào vậy về vì ví việc với vượt vụ
xem xấu xếp xin xử xu xuống
yếu yêu
bi co cua duoc gi khong la lenh nao nhanh nhieu rut toi
`)

// commonPhrases are product terms made of words that are names on their own, so only the whole phrase passes.
var commonPhrases = wordPairs(
	"hoa hồng", "hoa hong", "thu hồi", "thu hoi", "thu nhập", "trung bình", "trung binh", "an toàn", "thanh khoản", "thanh khoan", "thanh toán",
	"tài khoản", "tai khoan", "đối soát", "doi soat", "tài chính", "khả dụng", "kha dung", "dòng tiền", "dong tien", "đóng góp", "dong gop", "hoàn phí", "hoan phi",
	"hoàn tiền", "số dư", "so du", "tháng này", "tháng trước", "bình thường", "đại lý", "dai ly", "mạng lưới", "đăng ký", "ngày mai", "do you", "do i",
	"sản phẩm", "san pham", "giao dịch", "tổng hợp", "hoàn thành", "vàng bạc", "khối lượng", "khoi luong", "hiệu suất", "hieu suat", "tỷ lệ", "ty le",
	"quản lý", "xử lý", "mạnh nhất", "yếu nhất", "ngân hàng", "phát sinh", "lợi nhuận", "chi tiết", "chi trả", "thành công", "nguyên nhân", "hệ thống", "phân tích",
	"cảnh báo", "rủi ro", "tiếp theo", "để ý", "i do", "ước tính", "cao nhất", "cao hơn", "quá cao", "hiện tại", "hiện giờ", "hiện có", "thể hiện", "thực hiện", "hiệu quả", "cơ hội", "xu hướng",
	"kỳ này", "kỳ trước", "chu kỳ", "số lượng", "lưu ý", "lưu lượng", "chi phí", "phí rút", "liên quan", "quan trọng", "tổng quan", "quyết định", "giải quyết",
	"sử dụng", "lịch sử", "trở thành", "thành viên", "thế nào", "như thế", "thế này", "thị trường", "hiển thị", "thường xuyên", "tình hình", "tình trạng",
	"tỷ trọng", "tỉ trọng", "trường hợp", "tuyến dưới", "tuyến trên", "dự phóng", "dự kiến", "dự báo", "tiền thưởng",
	"hien tai", "cao nhat", "nhieu nhat", "lon nhat", "tot nhat", "it nhat", "tuyen duoi", "will i", "will my", "will it", "will the", "it will",
	"my account", "my agents", "my balance", "my best", "my biggest", "my branch", "my branches", "my cashflow", "my clawback", "my clawbacks", "my clients",
	"my commission", "my commissions", "my downline", "my earnings", "my network", "my payout", "my payouts", "my rebate", "my rebates", "my risk", "my risks",
	"my top", "my total", "my trades", "my traders", "my volume", "my wallet", "my withdrawal", "my withdrawals",
)

// lowerOnly are everyday words that are also names: they pass in lower case, while "Lại" or "My" may be a person.
var lowerOnly = wordSet("la lại my như tăng tiền tính từ")

func wordSet(words string) map[string]bool { return wordPairs(strings.Fields(words)...) }

func wordPairs(items ...string) map[string]bool {
	set := make(map[string]bool, len(items))
	for _, item := range items {
		set[norm.NFC.String(item)] = true
	}
	return set
}

func isCommon(word string) bool {
	lower := strings.ToLower(word)
	return commonWords[lower] && (word == lower || !lowerOnly[lower])
}

// isPhrase wants the second word in lower case, because "Thành Công" with two capitals is a person.
func isPhrase(first, second string) bool {
	return second == strings.ToLower(second) && commonPhrases[strings.ToLower(first)+" "+second]
}
