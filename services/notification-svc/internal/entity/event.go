package entity

import "github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"

type Channel = contracts.Channel

const (
	ChannelEmail    = contracts.ChannelEmail
	ChannelTelegram = contracts.ChannelTelegram
)

type TemplateID = contracts.TemplateID

const (
	TemplateWalletOtp     = contracts.TemplateWalletOtp
	TemplatePayoutReceipt = contracts.TemplatePayoutReceipt
	TemplateAdminAlert    = contracts.TemplateAdminAlert
)

// NotificationEvent represents the incoming Kafka message contract.
type NotificationEvent = contracts.NotificationEvent

// NotificationHealthResponse represents health check status of notification service.
type NotificationHealthResponse struct {
	Service   string `json:"service" example:"notification-svc"`
	Status    string `json:"status" example:"UP"`
	Timestamp string `json:"timestamp" example:"2026-10-26T00:00:00Z"`
	Provider  string `json:"provider" example:"smtp"`
}

// TestSendResponse represents acknowledgment of a test email dispatch.
type TestSendResponse struct {
	Recipient string     `json:"recipient" example:"trader@example.com"`
	Template  TemplateID `json:"template" example:"WALLET_OTP"`
	Provider  string     `json:"provider" example:"smtp"`
}

