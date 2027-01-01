package contracts

// Channel represents notification delivery channel.
type Channel string

const (
	ChannelEmail      Channel = "EMAIL"
	ChannelTelegram   Channel = "TELEGRAM"
	ChannelDiscord    Channel = "DISCORD"
	ChannelWebhook    Channel = "WEBHOOK"
	ChannelAdminAlert Channel = "ADMIN_ALERT"
)

// TemplateID represents the predefined notification template ID.
type TemplateID string

const (
	TemplateLoginCode     TemplateID = "LOGIN_CODE"
	TemplateWalletOtp     TemplateID = "WALLET_OTP"
	TemplatePayoutReceipt TemplateID = "PAYOUT_RECEIPT"
	TemplateAdminAlert    TemplateID = "ADMIN_ALERT"
)

// TopicNotificationEvents carries email and notification dispatch requests.
const TopicNotificationEvents = "notification-events"

// NotificationEvent represents the incoming message contract for notifications.
type NotificationEvent struct {
	ID        string                 `json:"id"`
	Channel   Channel                `json:"channel"`
	Template  TemplateID             `json:"template"`
	Recipient string                 `json:"recipient"` // Email address or Telegram Chat ID
	Subject   string                 `json:"subject,omitempty"`
	Data      map[string]interface{} `json:"data"`
	CreatedAt string                 `json:"created_at"`
}
