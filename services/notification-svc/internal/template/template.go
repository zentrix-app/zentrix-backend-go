package template

import (
	"bytes"
	"fmt"
	"html/template"
)

// RenderedEmail represents rendered email content with subject, HTML body, and plain text body.
type RenderedEmail struct {
	Subject  string `json:"subject" example:"Mã xác thực OTP đăng ký ví rút tiền - Zentrix"`
	HTMLBody string `json:"html_body" example:"<!DOCTYPE html><html>...</html>"`
	TextBody string `json:"text_body" example:"Mã OTP xác thực đăng ký ví Zentrix của bạn là: 888999 (Hết hạn trong 15 phút)."`
}

// RenderedAlert represents rendered admin alert content supporting email, Telegram HTML, and plain text.
type RenderedAlert struct {
	Subject      string `json:"subject" example:"[CẢNH BÁO - HIGH] unconfirmed transaction exceeded 2-hour timeout"`
	HTMLBody     string `json:"html_body" example:"<!DOCTYPE html><html>...</html>"`
	TelegramHTML string `json:"telegram_html" example:"🚨 <b>[ZENTRIX ADMIN ALERT]</b>\n<b>Mức độ:</b> <code>HIGH</code>\n..."`
	TextBody     string `json:"text_body" example:"[CẢNH BÁO QUẢN TRỊ ZENTRIX] Mức độ: HIGH | Lý do: ..."`
}

// ToRenderedEmail converts a RenderedAlert into a RenderedEmail for preview and email delivery.
func (a *RenderedAlert) ToRenderedEmail() *RenderedEmail {
	if a == nil {
		return nil
	}
	return &RenderedEmail{
		Subject:  a.Subject,
		HTMLBody: a.HTMLBody,
		TextBody: a.TextBody,
	}
}

const walletOtpHtmlTmpl = `<!DOCTYPE html>
<html>
<head>
<meta charset="utf-8">
<style>
  body { font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif; background-color: #0f172a; color: #f8fafc; margin: 0; padding: 24px; }
  .card { max-width: 520px; margin: 0 auto; background-color: #1e293b; border-radius: 12px; padding: 32px; border: 1px solid #334155; }
  .logo { font-size: 24px; font-weight: 800; color: #38bdf8; margin-bottom: 24px; letter-spacing: -0.5px; }
  .title { font-size: 18px; font-weight: 600; margin-bottom: 16px; color: #f1f5f9; }
  .code-box { background: #0f172a; border: 1px dashed #38bdf8; border-radius: 8px; padding: 16px; text-align: center; margin: 24px 0; }
  .otp-code { font-size: 36px; font-weight: 800; letter-spacing: 8px; color: #38bdf8; font-family: monospace; }
  .warning { color: #94a3b8; font-size: 13px; line-height: 1.6; margin-top: 16px; }
  .footer { margin-top: 32px; padding-top: 16px; border-top: 1px solid #334155; color: #64748b; font-size: 12px; text-align: center; }
</style>
</head>
<body>
<div class="card">
  <div class="logo">⚡ ZENTRIX</div>
  <div class="title">Xác thực đăng ký ví nhận hoa hồng</div>
  <p>Bạn vừa thực hiện đăng ký địa chỉ ví nhận tiền mã hóa (BEP-20) trên hệ thống Zentrix Affiliate.</p>
  <div class="code-box">
    <div class="otp-code">{{.otp_code}}</div>
  </div>
  <div class="warning">
    <p>⚠️ <strong>Lưu ý quan trọng:</strong></p>
    <ul>
      <li>Mã xác thực có hiệu lực trong vòng <strong>{{.expired_minutes}} phút</strong>.</li>
      <li>Nhập sai quá <strong>5 lần</strong>, mã OTP sẽ tự động bị hủy và bạn phải tạo yêu cầu mới.</li>
      <li>Tuyệt đối không chia sẻ mã này cho bất kỳ ai để đảm bảo an toàn tài sản.</li>
    </ul>
  </div>
  <div class="footer">
    Email tự động từ hệ thống bảo mật Zentrix. Vui lòng không phản hồi thư này.
  </div>
</div>
</body>
</html>`

const payoutReceiptHtmlTmpl = `<!DOCTYPE html>
<html>
<head>
<meta charset="utf-8">
<style>
  body { font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif; background-color: #0f172a; color: #f8fafc; margin: 0; padding: 24px; }
  .card { max-width: 520px; margin: 0 auto; background-color: #1e293b; border-radius: 12px; padding: 32px; border: 1px solid #334155; }
  .logo { font-size: 24px; font-weight: 800; color: #10b981; margin-bottom: 24px; }
  .amount { font-size: 32px; font-weight: 800; color: #10b981; margin: 16px 0; }
  .detail-row { display: flex; justify-content: space-between; padding: 10px 0; border-bottom: 1px solid #334155; font-size: 14px; }
  .label { color: #94a3b8; }
  .value { color: #f8fafc; font-weight: 500; font-family: monospace; word-break: break-all; }
  .tx-link { color: #38bdf8; text-decoration: none; }
  .footer { margin-top: 32px; padding-top: 16px; border-top: 1px solid #334155; color: #64748b; font-size: 12px; text-align: center; }
</style>
</head>
<body>
<div class="card">
  <div class="logo">⚡ ZENTRIX PAYOUT</div>
  <p>Lệnh rút tiền hoa hồng của bạn đã được xác nhận thành công trên mạng lưới BNB Smart Chain (BEP-20)!</p>
  <div class="amount">+{{.receive_amount}} USDT</div>
  <div class="detail-row"><span class="label">Tổng rút:</span><span class="value">{{.amount}} USDT</span></div>
  <div class="detail-row"><span class="label">Phí rút:</span><span class="value">{{.fee}} USDT</span></div>
  <div class="detail-row"><span class="label">Ví nhận:</span><span class="value">{{.wallet_address}}</span></div>
  <div class="detail-row"><span class="label">Mã giao dịch (TxHash):</span><span class="value"><a class="tx-link" href="https://bscscan.com/tx/{{.tx_hash}}" target="_blank">{{.tx_hash}}</a></span></div>
  <div class="footer">
    Giao dịch đã được ghi nhận vào sổ cái Zentrix Ledger.
  </div>
</div>
</body>
</html>`

const adminAlertHtmlTmpl = `<!DOCTYPE html>
<html>
<head>
<meta charset="utf-8">
<style>
  body { font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif; background-color: #0f172a; color: #f8fafc; margin: 0; padding: 24px; }
  .card { max-width: 520px; margin: 0 auto; background-color: #1e293b; border-radius: 12px; padding: 32px; border: 1px solid #334155; }
  .logo { font-size: 24px; font-weight: 800; color: #ef4444; margin-bottom: 24px; }
  .title { font-size: 18px; font-weight: 600; margin-bottom: 16px; color: #f1f5f9; }
  .reason-box { background: #0f172a; border-left: 4px solid #ef4444; border-radius: 4px; padding: 14px 16px; margin: 20px 0; font-size: 14px; line-height: 1.5; color: #fca5a5; }
  .detail-row { display: flex; justify-content: space-between; padding: 10px 0; border-bottom: 1px solid #334155; font-size: 14px; }
  .label { color: #94a3b8; }
  .value { color: #f8fafc; font-weight: 500; font-family: monospace; word-break: break-all; }
  .tx-link { color: #38bdf8; text-decoration: none; }
  .severity-badge { display: inline-block; background-color: #7f1d1d; color: #fca5a5; padding: 2px 8px; border-radius: 4px; font-size: 12px; font-weight: bold; }
  .footer { margin-top: 32px; padding-top: 16px; border-top: 1px solid #334155; color: #64748b; font-size: 12px; text-align: center; }
</style>
</head>
<body>
<div class="card">
  <div class="logo">🚨 ZENTRIX ADMIN ALERT</div>
  <div class="title">Cảnh báo hệ thống quản trị</div>
  <div class="detail-row"><span class="label">Mức độ:</span><span class="value"><span class="severity-badge">{{.severity}}</span></span></div>
  <div class="reason-box"><strong>Lý do:</strong> {{.reason}}</div>
  {{if .withdrawal_id}}<div class="detail-row"><span class="label">Withdrawal ID:</span><span class="value">{{.withdrawal_id}}</span></div>{{end}}
  {{if .tx_hash}}<div class="detail-row"><span class="label">Mã giao dịch (TxHash):</span><span class="value"><a class="tx-link" href="https://bscscan.com/tx/{{.tx_hash}}" target="_blank">{{.tx_hash}}</a></span></div>{{end}}
  <div class="footer">
    Thông báo khẩn từ hệ thống cảnh báo tự động Zentrix. Vui lòng kiểm tra và xử lý ngay.
  </div>
</div>
</body>
</html>`

const adminAlertTelegramTmpl = `🚨 <b>[ZENTRIX ADMIN ALERT]</b>
<b>Mức độ:</b> <code>{{.severity}}</code>
<b>Lý do:</b> {{.reason}}
{{if .withdrawal_id}}<b>Withdrawal ID:</b> <code>{{.withdrawal_id}}</code>
{{end}}{{if .tx_hash}}<b>TxHash:</b> <code>{{.tx_hash}}</code>
{{end}}`

// RenderWalletOtp renders email content for WALLET_OTP.
// It supports dual keys: "otp_code" (emitted by wallet-svc) and "otp" (used in test fixtures).
func RenderWalletOtp(data map[string]interface{}) (*RenderedEmail, error) {
	if data == nil {
		return nil, fmt.Errorf("template data cannot be nil")
	}

	var otpCode string
	if val, ok := data["otp_code"]; ok && val != nil {
		otpCode = fmt.Sprintf("%v", val)
	} else if val, ok := data["otp"]; ok && val != nil {
		otpCode = fmt.Sprintf("%v", val)
	}

	if otpCode == "" {
		return nil, fmt.Errorf("missing otp code in template data")
	}

	expiredMinutes := data["expired_minutes"]
	if expiredMinutes == nil {
		expiredMinutes = 15
	}

	tmpl, err := template.New("walletOtp").Parse(walletOtpHtmlTmpl)
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, map[string]interface{}{
		"otp_code":        otpCode,
		"expired_minutes": expiredMinutes,
	}); err != nil {
		return nil, err
	}

	text := fmt.Sprintf("Mã OTP xác thực đăng ký ví Zentrix của bạn là: %s (Hết hạn trong %v phút). Không chia sẻ mã này.", otpCode, expiredMinutes)

	return &RenderedEmail{
		Subject:  "Mã xác thực OTP đăng ký ví rút tiền - Zentrix",
		HTMLBody: buf.String(),
		TextBody: text,
	}, nil
}

// RenderPayoutReceipt renders email content for PAYOUT_RECEIPT.
func RenderPayoutReceipt(data map[string]interface{}) (*RenderedEmail, error) {
	if data == nil {
		return nil, fmt.Errorf("template data cannot be nil")
	}

	tmpl, err := template.New("payoutReceipt").Parse(payoutReceiptHtmlTmpl)
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return nil, err
	}

	text := fmt.Sprintf("Lệnh rút tiền thành công: %v USDT về ví %v. TxHash: %v", data["receive_amount"], data["wallet_address"], data["tx_hash"])

	return &RenderedEmail{
		Subject:  "Biên lai xác nhận rút tiền thành công - Zentrix",
		HTMLBody: buf.String(),
		TextBody: text,
	}, nil
}

// RenderAdminAlert renders multi-channel alert content for ADMIN_ALERT.
// It generates both Telegram HTML and dark email HTML with severity, reason, withdrawal_id, and tx_hash.
func RenderAdminAlert(data map[string]interface{}) (*RenderedAlert, error) {
	if data == nil {
		data = make(map[string]interface{})
	}

	severity, _ := data["severity"].(string)
	if severity == "" {
		severity = "HIGH"
	}

	reason, _ := data["reason"].(string)
	if reason == "" {
		if msg, ok := data["message"].(string); ok && msg != "" {
			reason = msg
		} else {
			reason = "Hệ thống phát hiện sự cố cần kiểm tra"
		}
	}

	var withdrawalID string
	if val, ok := data["withdrawal_id"]; ok && val != nil {
		withdrawalID = fmt.Sprintf("%v", val)
	}

	var txHash string
	if val, ok := data["tx_hash"]; ok && val != nil {
		txHash = fmt.Sprintf("%v", val)
	}

	tmplData := map[string]interface{}{
		"severity":      severity,
		"reason":        reason,
		"withdrawal_id": withdrawalID,
		"tx_hash":       txHash,
	}

	// Render Email HTML
	emailTmpl, err := template.New("adminAlertEmail").Parse(adminAlertHtmlTmpl)
	if err != nil {
		return nil, fmt.Errorf("failed to parse admin alert email template: %w", err)
	}
	var emailBuf bytes.Buffer
	if err := emailTmpl.Execute(&emailBuf, tmplData); err != nil {
		return nil, fmt.Errorf("failed to execute admin alert email template: %w", err)
	}

	// Render Telegram HTML
	tgTmpl, err := template.New("adminAlertTg").Parse(adminAlertTelegramTmpl)
	if err != nil {
		return nil, fmt.Errorf("failed to parse admin alert telegram template: %w", err)
	}
	var tgBuf bytes.Buffer
	if err := tgTmpl.Execute(&tgBuf, tmplData); err != nil {
		return nil, fmt.Errorf("failed to execute admin alert telegram template: %w", err)
	}

	// Render plain text summary
	text := fmt.Sprintf("[CẢNH BÁO QUẢN TRỊ ZENTRIX] Mức độ: %s | Lý do: %s", severity, reason)
	if withdrawalID != "" {
		text += fmt.Sprintf(" | Withdrawal ID: %s", withdrawalID)
	}
	if txHash != "" {
		text += fmt.Sprintf(" | TxHash: %s", txHash)
	}

	subject := fmt.Sprintf("[CẢNH BÁO - %s] %s", severity, reason)

	return &RenderedAlert{
		Subject:      subject,
		HTMLBody:     emailBuf.String(),
		TelegramHTML: tgBuf.String(),
		TextBody:     text,
	}, nil
}
