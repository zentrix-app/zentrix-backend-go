package domain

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
