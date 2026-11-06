package entity

import "github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"

// NotificationHealthResponse represents health check status of notification service.
type NotificationHealthResponse struct {
	Service   string `json:"service" example:"notification-svc"`
	Status    string `json:"status" example:"UP"`
	Timestamp string `json:"timestamp" example:"2026-10-26T00:00:00Z"`
	Provider  string `json:"provider" example:"smtp"`
}

// TestSendResponse represents acknowledgment of a test notification dispatch.
type TestSendResponse struct {
	Channel   contracts.Channel    `json:"channel,omitempty" example:"EMAIL"`
	Recipient string               `json:"recipient" example:"trader@example.com"`
	Template  contracts.TemplateID `json:"template" example:"WALLET_OTP"`
	Provider  string               `json:"provider" example:"smtp"`
}

// PreviewResponse represents rendered template preview for email and telegram channels.
type PreviewResponse struct {
	Subject      string `json:"subject" example:"Mã xác thực OTP đăng ký ví rút tiền - Zentrix"`
	HTMLBody     string `json:"html_body" example:"<!DOCTYPE html><html>...</html>"`
	TextBody     string `json:"text_body" example:"Mã OTP xác thực đăng ký ví Zentrix của bạn là: 888999 (Hết hạn trong 15 phút)."`
	TelegramHTML string `json:"telegram_html,omitempty" example:"🚨 <b>[ZENTRIX ADMIN ALERT]</b>\n..."`
}
