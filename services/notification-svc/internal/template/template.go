package template

import (
	"bytes"
	"fmt"
	"html/template"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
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

const adminAlertTelegramTmpl = `🚨 <b>[ZENTRIX ADMIN ALERT]</b>
<b>Mức độ:</b> <code>{{.severity}}</code>
<b>Lý do:</b> {{.reason}}
{{if .withdrawal_id}}<b>Withdrawal ID:</b> <code>{{.withdrawal_id}}</code>
{{end}}{{if .tx_hash}}<b>TxHash:</b> <code>{{.tx_hash}}</code>
{{end}}`

// Normalize fills aliases and defaults that producers may leave out.
func Normalize(key contracts.TemplateID, data map[string]any) map[string]any {
	out := make(map[string]any, len(data)+2)
	for k, v := range data {
		out[k] = v
	}
	setDefault := func(name string, fallback any) {
		if text(out, name) == "" {
			out[name] = fallback
		}
	}
	switch key {
	case contracts.TemplateWalletOtp:
		setDefault("otp_code", out["otp"])
		setDefault("expired_minutes", 15)
	case contracts.TemplateAdminAlert:
		setDefault("severity", "HIGH")
		setDefault("reason", out["message"])
		setDefault("reason", "Hệ thống phát hiện sự cố cần kiểm tra")
	}
	return out
}

// RenderDefault renders key with its default text.
func RenderDefault(key contracts.TemplateID, data map[string]any) (*RenderedEmail, error) {
	if data == nil {
		return nil, fmt.Errorf("template data cannot be nil")
	}
	d, ok := Lookup(key)
	if !ok {
		return nil, fmt.Errorf("unknown email %s", key)
	}
	return d.Render(d.Default, Normalize(key, data))
}

// RenderWalletOtp renders WALLET_OTP with its default text; the code is read from "otp_code" or "otp".
func RenderWalletOtp(data map[string]interface{}) (*RenderedEmail, error) {
	return RenderDefault(contracts.TemplateWalletOtp, data)
}

// RenderPayoutReceipt renders PAYOUT_RECEIPT with its default text.
func RenderPayoutReceipt(data map[string]interface{}) (*RenderedEmail, error) {
	return RenderDefault(contracts.TemplatePayoutReceipt, data)
}

// RenderAdminAlert renders multi-channel alert content for ADMIN_ALERT.
// It generates both Telegram HTML and email HTML with severity, reason, withdrawal_id, and tx_hash.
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

	email, err := RenderDefault(contracts.TemplateAdminAlert, tmplData)
	if err != nil {
		return nil, fmt.Errorf("failed to render admin alert email: %w", err)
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
		HTMLBody:     email.HTMLBody,
		TelegramHTML: tgBuf.String(),
		TextBody:     text,
	}, nil
}
