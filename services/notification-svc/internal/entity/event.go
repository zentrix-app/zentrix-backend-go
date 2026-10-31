package entity

type Channel string

const (
	ChannelEmail    Channel = "EMAIL"
	ChannelTelegram Channel = "TELEGRAM"
)

type TemplateID string

const (
	TemplateWalletOtp     TemplateID = "WALLET_OTP"
	TemplatePayoutReceipt TemplateID = "PAYOUT_RECEIPT"
	TemplateAdminAlert    TemplateID = "ADMIN_ALERT"
)

// NotificationEvent represents the incoming Kafka message contract.
type NotificationEvent struct {
	ID        string                 `json:"id"`
	Channel   Channel                `json:"channel"`
	Template  TemplateID             `json:"template"`
	Recipient string                 `json:"recipient"` // Email address or Telegram Chat ID
	Subject   string                 `json:"subject,omitempty"`
	Data      map[string]interface{} `json:"data"`
	CreatedAt string                 `json:"created_at"`
}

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

