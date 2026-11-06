package testutil

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
)

// Fixture constants
const (
	DefaultTestEmailRecipient = "trader@zentrix.io"
	DefaultTestAdminChatID    = "-1001234567890"
	DefaultTestTxHash         = "0x4f8b9a1e3d2c5e7a9b0c2d4e6f8a1b3c5d7e9f0a2b4c6d8e0f1a3b5c7d9e1f2a"
	DefaultTestWalletAddress  = "0x71C84542D522F05670Ba888687a53E26148B6904"
)

// ValidWalletOtpEvent returns a valid contracts.NotificationEvent for WALLET_OTP.
func ValidWalletOtpEvent(id string, otpCode string) *contracts.NotificationEvent {
	if id == "" {
		id = "evt-wallet-otp-test-001"
	}
	if otpCode == "" {
		otpCode = "859124"
	}
	return &contracts.NotificationEvent{
		ID:        id,
		Channel:   contracts.ChannelEmail,
		Template:  contracts.TemplateWalletOtp,
		Recipient: DefaultTestEmailRecipient,
		Subject:   "Mã xác thực OTP đăng ký ví rút tiền - Zentrix",
		Data: map[string]interface{}{
			"otp_code":        otpCode,
			"expired_minutes": 15,
		},
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
}

// ValidPayoutReceiptEvent returns a valid contracts.NotificationEvent for PAYOUT_RECEIPT.
func ValidPayoutReceiptEvent(id string, receiveAmount string) *contracts.NotificationEvent {
	if id == "" {
		id = "evt-payout-receipt-test-002"
	}
	if receiveAmount == "" {
		receiveAmount = "499.800000"
	}
	return &contracts.NotificationEvent{
		ID:        id,
		Channel:   contracts.ChannelEmail,
		Template:  contracts.TemplatePayoutReceipt,
		Recipient: DefaultTestEmailRecipient,
		Subject:   "Biên lai xác nhận rút tiền thành công - Zentrix",
		Data: map[string]interface{}{
			"amount":         "500.000000",
			"fee":            "0.200000",
			"receive_amount": receiveAmount,
			"wallet_address": DefaultTestWalletAddress,
			"tx_hash":        DefaultTestTxHash,
		},
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
}

// ValidAdminAlertTelegramEvent returns a valid contracts.NotificationEvent for ADMIN_ALERT over TELEGRAM.
func ValidAdminAlertTelegramEvent(id string, severity string, reason string) *contracts.NotificationEvent {
	if id == "" {
		id = "evt-admin-alert-tg-test-003"
	}
	if severity == "" {
		severity = "HIGH"
	}
	if reason == "" {
		reason = "Unconfirmed transaction exceeded 2-hour timeout"
	}
	return &contracts.NotificationEvent{
		ID:        id,
		Channel:   contracts.ChannelTelegram,
		Template:  contracts.TemplateAdminAlert,
		Recipient: DefaultTestAdminChatID,
		Subject:   fmt.Sprintf("[CẢNH BÁO - %s] %s", severity, reason),
		Data: map[string]interface{}{
			"severity":      severity,
			"reason":        reason,
			"withdrawal_id": "w-payout-test-8888",
			"tx_hash":       DefaultTestTxHash,
		},
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
}

// ValidAdminAlertEmailEvent returns a valid contracts.NotificationEvent for ADMIN_ALERT over EMAIL.
func ValidAdminAlertEmailEvent(id string, severity string, reason string) *contracts.NotificationEvent {
	if id == "" {
		id = "evt-admin-alert-email-test-004"
	}
	if severity == "" {
		severity = "CRITICAL"
	}
	if reason == "" {
		reason = "Security alert: multiple unauthorized withdrawal attempts"
	}
	return &contracts.NotificationEvent{
		ID:        id,
		Channel:   contracts.ChannelEmail,
		Template:  contracts.TemplateAdminAlert,
		Recipient: "admin-security@zentrix.io",
		Subject:   fmt.Sprintf("[CẢNH BÁO - %s] %s", severity, reason),
		Data: map[string]interface{}{
			"severity":      severity,
			"reason":        reason,
			"withdrawal_id": "w-security-test-9999",
			"tx_hash":       DefaultTestTxHash,
		},
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
}

// CustomEmailEvent creates an ad-hoc custom email notification event.
func CustomEmailEvent(id, recipient, subject, message string) *contracts.NotificationEvent {
	if id == "" {
		id = "evt-custom-test-005"
	}
	return &contracts.NotificationEvent{
		ID:        id,
		Channel:   contracts.ChannelEmail,
		Template:  "CUSTOM_ALERT",
		Recipient: recipient,
		Subject:   subject,
		Data: map[string]interface{}{
			"message": message,
		},
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
}

// MustJSON serializes an event to JSON bytes, panicking on serialization failure (safe for test fixtures).
func MustJSON(event *contracts.NotificationEvent) []byte {
	b, err := json.Marshal(event)
	if err != nil {
		panic(fmt.Sprintf("MustJSON failed: %v", err))
	}
	return b
}

// MalformedPayloads returns a slice of corrupt payloads for poison-pill testing.
func MalformedPayloads() [][]byte {
	return [][]byte{
		[]byte("{invalid json structure"),
		[]byte(""),
		[]byte("not json at all"),
		[]byte("{\"id\": \"unclosed string"),
		[]byte("12345"),
		[]byte("[1, 2, 3]"),
	}
}
