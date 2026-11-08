package contracts

// Standard microservice identifiers used across transactional outbox, telemetry, and health responses.
const (
	ServiceAuth         = "auth-svc"
	ServiceWallet       = "wallet_svc" // Underline matches outbox_worker registration in wallet-svc
	ServiceBroker       = "broker-svc"
	ServicePayout       = "payout-svc"
	ServiceNotification = "notification-svc"
)
