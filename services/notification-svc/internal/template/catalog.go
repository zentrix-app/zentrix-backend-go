package template

import "github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"

// TemplateLoginCode is sent by the broker's sign-in page, which reads its text from this service.
const TemplateLoginCode contracts.TemplateID = "LOGIN_CODE"

// TemplateInvoiceIssued is sent to a broker's billing address when an admin sends an invoice.
const TemplateInvoiceIssued contracts.TemplateID = "INVOICE_ISSUED"

// Source is the service that sends an email.
type Source string

const (
	SourceBackend Source = "BACKEND"
	SourceBroker  Source = "BROKER"
)

// Content is the text an admin may edit; {{name}} placeholders are filled when the email is sent.
type Content struct {
	Subject string `json:"subject"`
	Title   string `json:"title"`
	Body    string `json:"body"`
	Note    string `json:"note"`
}

// Variable is a placeholder and the sample value used by previews and test emails.
type Variable struct {
	Name   string `json:"name"`
	Label  string `json:"label"`
	Sample string `json:"sample"`
}

// row is one line of the details table; it is left out when its variable is empty.
type row struct {
	label, variable, format, linkPrefix string
}

// Definition is one kind of email. Its layout, code box and details are fixed in code.
type Definition struct {
	Key         contracts.TemplateID
	Name        string
	Description string
	Source      Source
	Default     Content
	Variables   []Variable
	// Secret is the variable holding a one-time code: never logged, never resent, never switched off.
	Secret string
	// Required emails cannot be switched off.
	Required bool

	highlight string
	rows      []row
}

const explorerTx = "https://bscscan.com/tx/"

var catalog = []Definition{
	{
		Key: TemplateLoginCode, Name: "Mã đăng nhập", Source: SourceBroker, Secret: "code", Required: true,
		Description: "Gửi khi người dùng đăng nhập bằng email",
		Default: Content{
			Subject: "Mã đăng nhập Zentrix: {{code}}",
			Title:   "Xác nhận đăng nhập",
			Body:    "Nhập mã dưới đây để đăng nhập vào Zentrix.",
			Note:    "Không phải bạn? Hãy bỏ qua email này, không ai đăng nhập được nếu thiếu mã. Zentrix không bao giờ hỏi mã của bạn qua điện thoại, tin nhắn hay email.",
		},
		Variables: []Variable{
			{"code", "Mã đăng nhập", "491478"}, {"email", "Email tài khoản", "trader@example.com"},
			{"device", "Thiết bị", "Chrome trên macOS"}, {"ip", "Địa chỉ IP", "203.0.113.7"},
			{"requested_at", "Lúc yêu cầu", "09:30, 24/12/2026"}, {"expires_at", "Lúc hết hạn", "09:40, 24/12/2026"},
		},
		rows: []row{{label: "Tài khoản", variable: "email"}, {label: "Thiết bị", variable: "device"}, {label: "Địa chỉ IP", variable: "ip"},
			{label: "Yêu cầu lúc", variable: "requested_at"}, {label: "Hết hạn lúc", variable: "expires_at"}},
	},
	{
		Key: contracts.TemplateWalletOtp, Name: "Mã OTP ví rút tiền", Source: SourceBackend, Secret: "otp_code", Required: true,
		Description: "Gửi khi thành viên đăng ký ví nhận tiền",
		Default: Content{
			Subject: "Mã xác thực OTP đăng ký ví rút tiền - Zentrix",
			Title:   "Xác nhận ví nhận tiền",
			Body:    "Bạn vừa đăng ký ví nhận tiền (BEP-20) trên Zentrix. Nhập mã dưới đây để xác nhận ví.",
			Note:    "Không chia sẻ mã này cho bất kỳ ai. Nhập sai quá 5 lần, mã sẽ bị huỷ. Nếu bạn không đăng ký ví, hãy bỏ qua email này.",
		},
		Variables: []Variable{{"otp_code", "Mã OTP", "481903"}, {"expired_minutes", "Số phút hiệu lực", "15"}},
		rows:      []row{{label: "Hiệu lực", variable: "expired_minutes", format: "%s phút"}},
	},
	{
		Key: contracts.TemplatePayoutReceipt, Name: "Biên lai rút tiền", Source: SourceBackend,
		Description: "Gửi khi lệnh rút đã thành công trên blockchain",
		Default: Content{
			Subject: "Biên lai xác nhận rút tiền thành công - Zentrix",
			Title:   "Rút tiền thành công",
			Body:    "Tiền đã được chuyển về ví của bạn trên mạng BNB Smart Chain (BEP-20).",
			Note:    "Giao dịch đã được ghi vào sổ cái Zentrix. Bạn có thể bấm vào mã giao dịch để đối chiếu trên BscScan.",
		},
		Variables: []Variable{
			{"receive_amount", "Số tiền nhận", "249.500000"}, {"amount", "Tổng rút", "250.000000"}, {"fee", "Phí rút", "0.500000"},
			{"wallet_address", "Ví nhận", "0x8A3f0000000000000000000000000000000001F02"},
			{"tx_hash", "Mã giao dịch", "0x9c1e000000000000000000000000000000000000000000000000000000004b7a"},
		},
		highlight: "{{receive_amount}} USDT",
		rows: []row{{label: "Tổng rút", variable: "amount", format: "%s USDT"}, {label: "Phí rút", variable: "fee", format: "%s USDT"},
			{label: "Ví nhận", variable: "wallet_address"}, {label: "Mã giao dịch", variable: "tx_hash", linkPrefix: explorerTx}},
	},
	{
		Key: contracts.TemplateMemberNotice, Name: "Thông báo cho thành viên", Source: SourceBackend,
		Description: "Gửi kèm mỗi thông báo trong hộp thư của thành viên. Tắt đi thì thông báo bảo mật vẫn được gửi",
		Default: Content{
			Subject: "{{title}} - Zentrix",
			Title:   "{{title}}",
			Body:    "{{message}}",
			Note:    "Bạn có thể tắt email thông báo trong phần Cài đặt. Thông báo bảo mật luôn được gửi.",
		},
		Variables: []Variable{
			{"title", "Tiêu đề", "Hoa hồng đã về số dư"},
			{"message", "Nội dung", "Bạn vừa nhận 125.50 USD hoa hồng vào số dư khả dụng."},
		},
	},
	{
		// Required: an invoice is sent by hand, so a switch would make "sent" untrue.
		Key: TemplateInvoiceIssued, Name: "Hóa đơn dịch vụ", Source: SourceBackend, Required: true,
		Description: "Gửi tới email nhận hóa đơn của sàn khi admin gửi hóa đơn",
		Default: Content{
			Subject: "Hóa đơn {{number}} kỳ {{period}} - Zentrix",
			Title:   "Hóa đơn {{number}}",
			Body:    "Zentrix gửi bạn hóa đơn dịch vụ kỳ {{period}}.\n{{lines_text}}",
			Note:    "Vui lòng thanh toán trước hạn. Nếu bạn đã thanh toán, hãy bỏ qua email này.",
		},
		Variables: []Variable{
			{"number", "Số hóa đơn", "INV-2026-0012"}, {"period", "Kỳ", "12/2026"}, {"total_usd", "Tổng tiền", "499.00"},
			{"due_at", "Hạn thanh toán", "15/01/2027"}, {"lines_text", "Các khoản", "Gói Pro: 399.00 USD\nVượt hạn mức: 100.00 USD"},
		},
		highlight: "{{total_usd}} USD",
		rows:      []row{{label: "Số hóa đơn", variable: "number"}, {label: "Kỳ", variable: "period"}, {label: "Hạn thanh toán", variable: "due_at"}},
	},
	{
		Key: contracts.TemplateAdminAlert, Name: "Cảnh báo quản trị", Source: SourceBackend, Required: true,
		Description: "Kênh dự phòng khi Discord hoặc Telegram không gửi được cảnh báo",
		Default: Content{
			Subject: "[CẢNH BÁO - {{severity}}] {{reason}}",
			Title:   "Cảnh báo hệ thống",
			Body:    "{{reason}}",
			Note:    "Cảnh báo tự động từ Zentrix. Vui lòng kiểm tra và xử lý ngay.",
		},
		Variables: []Variable{
			{"severity", "Mức độ", "HIGH"}, {"reason", "Lý do", "Giao dịch chưa được xác nhận sau 2 giờ"},
			{"withdrawal_id", "Mã lệnh rút", "7c9e6679-7425-40de-944b-e07fc1f90ae7"}, {"tx_hash", "Mã giao dịch", "0x9c1e…4b7a"},
		},
		rows: []row{{label: "Mức độ", variable: "severity"}, {label: "Mã lệnh rút", variable: "withdrawal_id"},
			{label: "Mã giao dịch", variable: "tx_hash", linkPrefix: explorerTx}},
	},
}

// Catalog lists every email in display order.
func Catalog() []Definition { return catalog }

// Lookup returns the definition of key.
func Lookup(key contracts.TemplateID) (Definition, bool) {
	for _, d := range catalog {
		if d.Key == key {
			return d, true
		}
	}
	return Definition{}, false
}

// Resendable is false for emails with a one-time code, whose data is never stored.
func (d Definition) Resendable() bool { return d.Source == SourceBackend && d.Secret == "" }

// Samples is the data of previews and test emails.
func (d Definition) Samples() map[string]any {
	out := make(map[string]any, len(d.Variables))
	for _, v := range d.Variables {
		out[v.Name] = v.Sample
	}
	return out
}

// Pick keeps only the variables this email uses.
func (d Definition) Pick(data map[string]any) map[string]any {
	out := make(map[string]any, len(d.Variables))
	for _, v := range d.Variables {
		if val, ok := data[v.Name]; ok && val != nil {
			out[v.Name] = val
		}
	}
	return out
}
