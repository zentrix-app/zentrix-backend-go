package service_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/idempotency"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/sender"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
)

func setupTestService(t *testing.T) (*sender.MockEmailSender, *sender.MockTelegramSender, idempotency.Deduplicator, service.NotificationService) {
	mockEmail := sender.NewMockEmailSender(nil)
	mockTg := sender.NewMockTelegramSender(nil)
	memDedup := idempotency.NewInMemoryDeduplicator(24*time.Hour, 5*time.Minute)
	t.Cleanup(func() {
		_ = memDedup.Close()
	})

	svc := service.NewNotificationService(mockEmail, mockTg, memDedup, "-100987654321", nil)
	return mockEmail, mockTg, memDedup, svc
}

func TestNotificationService_WalletOtpEmail(t *testing.T) {
	mockEmail, _, _, notifSvc := setupTestService(t)

	event := &contracts.NotificationEvent{
		ID:        "evt-otp-001",
		Channel:   contracts.ChannelEmail,
		Template:  contracts.TemplateWalletOtp,
		Recipient: "trader@gmail.com",
		Data: map[string]interface{}{
			"otp_code":        "859124",
			"expired_minutes": 15,
		},
	}

	err := notifSvc.ProcessNotification(context.Background(), event)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	sentMails := mockEmail.GetSentMails()
	if len(sentMails) != 1 {
		t.Fatalf("expected 1 sent mail, got: %d", len(sentMails))
	}

	record := sentMails[0]
	if record.To != "trader@gmail.com" {
		t.Errorf("expected recipient trader@gmail.com, got: %s", record.To)
	}
	if !strings.Contains(record.HTMLBody, "859124") {
		t.Errorf("expected HTML body to contain OTP 859124")
	}
	if !strings.Contains(record.TextBody, "859124") {
		t.Errorf("expected Text body to contain OTP 859124")
	}
}

func TestNotificationService_PayoutReceiptEmail(t *testing.T) {
	mockEmail, _, _, notifSvc := setupTestService(t)

	event := &contracts.NotificationEvent{
		ID:        "evt-payout-002",
		Channel:   contracts.ChannelEmail,
		Template:  contracts.TemplatePayoutReceipt,
		Recipient: "trader@gmail.com",
		Data: map[string]interface{}{
			"amount":         "400.000000",
			"fee":            "0.200000",
			"receive_amount": "399.800000",
			"wallet_address": "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed",
			"tx_hash":        "0x9c1fe2a4",
		},
	}

	err := notifSvc.ProcessNotification(context.Background(), event)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	sentMails := mockEmail.GetSentMails()
	if len(sentMails) != 1 {
		t.Fatalf("expected 1 sent mail, got: %d", len(sentMails))
	}

	record := sentMails[0]
	if !strings.Contains(record.HTMLBody, "399.800000") {
		t.Errorf("expected HTML body to contain receive amount")
	}
	if !strings.Contains(record.HTMLBody, "0x9c1fe2a4") {
		t.Errorf("expected HTML body to contain txHash")
	}
}

func TestNotificationService_AdminAlertEmail(t *testing.T) {
	mockEmail, _, _, notifSvc := setupTestService(t)

	event := &contracts.NotificationEvent{
		ID:        "evt-alert-email-003",
		Channel:   contracts.ChannelEmail,
		Template:  contracts.TemplateAdminAlert,
		Recipient: "admin@zentrix.com",
		Data: map[string]interface{}{
			"severity":      "CRITICAL",
			"reason":        "Database transaction lock detected",
			"withdrawal_id": "wd-789",
			"tx_hash":       "0xdeadbeef",
		},
	}

	err := notifSvc.ProcessNotification(context.Background(), event)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	sentMails := mockEmail.GetSentMails()
	if len(sentMails) != 1 {
		t.Fatalf("expected 1 sent email, got: %d", len(sentMails))
	}

	record := sentMails[0]
	if !strings.Contains(record.Subject, "CRITICAL") {
		t.Errorf("expected subject to contain severity CRITICAL, got: %s", record.Subject)
	}
	if !strings.Contains(record.HTMLBody, "Database transaction lock detected") {
		t.Errorf("expected HTML body to contain alert reason")
	}
	if !strings.Contains(record.HTMLBody, "wd-789") {
		t.Errorf("expected HTML body to contain withdrawal ID")
	}
}

func TestNotificationService_Telegram_AdminAlert_FallbackGroup(t *testing.T) {
	_, mockTg, _, notifSvc := setupTestService(t)

	event := &contracts.NotificationEvent{
		ID:        "evt-tg-001",
		Channel:   contracts.ChannelTelegram,
		Template:  contracts.TemplateAdminAlert,
		Recipient: "admin-alert-group",
		Data: map[string]interface{}{
			"severity":      "HIGH",
			"reason":        "Unconfirmed payout timeout exceeded",
			"withdrawal_id": "wd-555",
			"tx_hash":       "0x123abc",
		},
	}

	err := notifSvc.ProcessNotification(context.Background(), event)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	messages := mockTg.GetSentMessages()
	if len(messages) != 1 {
		t.Fatalf("expected 1 sent telegram message, got: %d", len(messages))
	}

	msg := messages[0]
	if msg.ChatID != "-100987654321" {
		t.Errorf("expected fallback chatID -100987654321, got: %s", msg.ChatID)
	}
	if !strings.Contains(msg.Text, "ZENTRIX ADMIN ALERT") {
		t.Errorf("expected Telegram text to contain alert title, got: %s", msg.Text)
	}
	if !strings.Contains(msg.Text, "wd-555") {
		t.Errorf("expected Telegram text to contain withdrawal ID, got: %s", msg.Text)
	}
}

func TestNotificationService_Telegram_ExplicitRecipient(t *testing.T) {
	_, mockTg, _, notifSvc := setupTestService(t)

	event := &contracts.NotificationEvent{
		ID:        "evt-tg-002",
		Channel:   contracts.ChannelTelegram,
		Template:  contracts.TemplateAdminAlert,
		Recipient: "-100111222333",
		Data: map[string]interface{}{
			"severity": "LOW",
			"reason":   "Informational health check probe",
		},
	}

	err := notifSvc.ProcessNotification(context.Background(), event)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	messages := mockTg.GetSentMessages()
	if len(messages) != 1 {
		t.Fatalf("expected 1 sent message, got: %d", len(messages))
	}

	if messages[0].ChatID != "-100111222333" {
		t.Errorf("expected explicit chat ID -100111222333, got: %s", messages[0].ChatID)
	}
}

func TestNotificationService_Telegram_MissingChatID_Error(t *testing.T) {
	mockEmail := sender.NewMockEmailSender(nil)
	mockTg := sender.NewMockTelegramSender(nil)
	// adminChatID is empty
	svc := service.NewNotificationService(mockEmail, mockTg, nil, "", nil)

	event := &contracts.NotificationEvent{
		ID:        "evt-tg-err",
		Channel:   contracts.ChannelTelegram,
		Template:  contracts.TemplateAdminAlert,
		Recipient: "",
		Data:      map[string]interface{}{"message": "test alert"},
	}

	err := svc.ProcessNotification(context.Background(), event)
	if err == nil {
		t.Fatalf("expected error for empty telegram recipient, got nil")
	}
	if !strings.Contains(err.Error(), "telegram chat ID is required") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestNotificationService_Deduplication_SkipsDuplicate(t *testing.T) {
	mockEmail, _, _, notifSvc := setupTestService(t)

	event := &contracts.NotificationEvent{
		ID:        "evt-dup-unique-id",
		Channel:   contracts.ChannelEmail,
		Template:  contracts.TemplateWalletOtp,
		Recipient: "trader@gmail.com",
		Data: map[string]interface{}{
			"otp_code": "123456",
		},
	}

	// First execution: should process
	err := notifSvc.ProcessNotification(context.Background(), event)
	if err != nil {
		t.Fatalf("first dispatch failed: %v", err)
	}
	if len(mockEmail.GetSentMails()) != 1 {
		t.Fatalf("expected 1 sent mail, got: %d", len(mockEmail.GetSentMails()))
	}

	// Second execution with identical event.ID: must be skipped cleanly (return nil)
	err = notifSvc.ProcessNotification(context.Background(), event)
	if err != nil {
		t.Fatalf("second dispatch returned unexpected error: %v", err)
	}
	if len(mockEmail.GetSentMails()) != 1 {
		t.Errorf("duplicate event was dispatched again! sent mail count: %d", len(mockEmail.GetSentMails()))
	}
}

type failingDeduplicator struct{}

func (f *failingDeduplicator) ShouldProcess(ctx context.Context, eventID string) (bool, error) {
	return false, errors.New("simulated deduplicator redis error")
}

func (f *failingDeduplicator) Release(ctx context.Context, eventID string) error {
	return nil
}

func (f *failingDeduplicator) Close() error {
	return nil
}

func TestNotificationService_Deduplication_Error(t *testing.T) {
	mockEmail := sender.NewMockEmailSender(nil)
	svc := service.NewNotificationService(mockEmail, nil, &failingDeduplicator{}, "", nil)

	event := &contracts.NotificationEvent{
		ID:        "evt-dedup-err",
		Channel:   contracts.ChannelEmail,
		Recipient: "user@zentrix.com",
		Template:  contracts.TemplateWalletOtp,
		Data:      map[string]interface{}{"otp_code": "111222"},
	}

	err := svc.ProcessNotification(context.Background(), event)
	if err == nil {
		t.Fatalf("expected error when deduplicator fails, got nil")
	}
	if !strings.Contains(err.Error(), "idempotency check failed") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestNotificationService_UnsupportedChannel(t *testing.T) {
	_, _, _, notifSvc := setupTestService(t)

	event := &contracts.NotificationEvent{
		ID:        "evt-sms-001",
		Channel:   "SMS",
		Recipient: "+1234567890",
		Data:      map[string]interface{}{"message": "hello"},
	}

	err := notifSvc.ProcessNotification(context.Background(), event)
	if err == nil {
		t.Fatalf("expected error for unsupported channel, got nil")
	}
	if !strings.Contains(err.Error(), "unsupported notification channel") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestNotificationService_NilEvent(t *testing.T) {
	_, _, _, notifSvc := setupTestService(t)

	err := notifSvc.ProcessNotification(context.Background(), nil)
	if err == nil {
		t.Fatalf("expected error for nil event, got nil")
	}
}

func TestNotificationService_EmptyRecipientEmail(t *testing.T) {
	_, _, _, notifSvc := setupTestService(t)

	event := &contracts.NotificationEvent{
		ID:        "evt-empty-email",
		Channel:   contracts.ChannelEmail,
		Template:  contracts.TemplateWalletOtp,
		Recipient: "   ",
		Data:      map[string]interface{}{"otp_code": "123456"},
	}

	err := notifSvc.ProcessNotification(context.Background(), event)
	if err == nil {
		t.Fatalf("expected error for empty recipient email, got nil")
	}
	if !strings.Contains(err.Error(), "recipient email address cannot be empty") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestNotificationService_RenderPreview(t *testing.T) {
	_, _, _, notifSvc := setupTestService(t)

	// 1. Preview Wallet OTP
	previewOtp, err := notifSvc.RenderPreview(contracts.TemplateWalletOtp, map[string]interface{}{
		"otp_code":        "654321",
		"expired_minutes": 10,
	})
	if err != nil {
		t.Fatalf("preview wallet OTP failed: %v", err)
	}
	if !strings.Contains(previewOtp.HTMLBody, "654321") {
		t.Errorf("preview HTML does not contain OTP code")
	}

	// 2. Preview Payout Receipt
	previewPayout, err := notifSvc.RenderPreview(contracts.TemplatePayoutReceipt, map[string]interface{}{
		"receive_amount": "50.000000",
		"wallet_address": "0xabc",
		"tx_hash":        "0x123",
	})
	if err != nil {
		t.Fatalf("preview payout failed: %v", err)
	}
	if !strings.Contains(previewPayout.HTMLBody, "50.000000") {
		t.Errorf("preview HTML does not contain receive amount")
	}

	// 3. Preview Admin Alert
	previewAlert, err := notifSvc.RenderPreview(contracts.TemplateAdminAlert, map[string]interface{}{
		"severity": "HIGH",
		"reason":   "Admin preview test reason",
	})
	if err != nil {
		t.Fatalf("preview admin alert failed: %v", err)
	}
	if !strings.Contains(previewAlert.HTMLBody, "Admin preview test reason") {
		t.Errorf("preview HTML does not contain alert reason")
	}

	// 4. Preview default fallback
	previewDefault, err := notifSvc.RenderPreview("CUSTOM_TEMPLATE", map[string]interface{}{
		"message": "Custom sample message",
	})
	if err != nil {
		t.Fatalf("preview custom fallback failed: %v", err)
	}
	if !strings.Contains(previewDefault.HTMLBody, "Custom sample message") {
		t.Errorf("preview HTML does not contain custom message")
	}
}

func TestNotificationService_MinimalConfiguration(t *testing.T) {
	mockEmail := sender.NewMockEmailSender(nil)
	svc := service.NewNotificationService(mockEmail, nil, nil, "", nil)

	event := &contracts.NotificationEvent{
		ID:        "evt-minimal-001",
		Channel:   contracts.ChannelEmail,
		Template:  contracts.TemplateWalletOtp,
		Recipient: "minimal@zentrix.com",
		Data: map[string]interface{}{
			"otp_code": "999888",
		},
	}

	err := svc.ProcessNotification(context.Background(), event)
	if err != nil {
		t.Fatalf("minimal service failed to process notification: %v", err)
	}

	sentMails := mockEmail.GetSentMails()
	if len(sentMails) != 1 {
		t.Fatalf("expected 1 sent mail, got: %d", len(sentMails))
	}
	if sentMails[0].To != "minimal@zentrix.com" {
		t.Errorf("expected recipient minimal@zentrix.com, got: %s", sentMails[0].To)
	}
}

func TestNotificationService_DefaultTemplateEscapesMessage(t *testing.T) {
	mockEmail, mockTg, _, notifSvc := setupTestService(t)
	const msg = `<img src=x onerror=alert(1)> & co`
	const escaped = `&lt;img src=x onerror=alert(1)&gt; &amp; co`

	err := notifSvc.ProcessNotification(context.Background(), &contracts.NotificationEvent{
		ID: "evt-custom-email", Channel: contracts.ChannelEmail, Template: "CUSTOM",
		Recipient: "trader@gmail.com", Data: map[string]interface{}{"message": msg},
	})
	if err != nil {
		t.Fatalf("email dispatch failed: %v", err)
	}
	if got := mockEmail.GetSentMails()[0].HTMLBody; got != "<p>"+escaped+"</p>" {
		t.Errorf("email HTML not escaped: %s", got)
	}

	preview, err := notifSvc.RenderPreview("CUSTOM", map[string]interface{}{"message": msg})
	if err != nil {
		t.Fatalf("preview failed: %v", err)
	}
	if preview.HTMLBody != "<p>"+escaped+"</p>" {
		t.Errorf("preview HTML not escaped: %s", preview.HTMLBody)
	}

	err = notifSvc.ProcessNotification(context.Background(), &contracts.NotificationEvent{
		ID: "evt-custom-tg", Channel: contracts.ChannelTelegram, Template: "CUSTOM",
		Recipient: "-100111", Data: map[string]interface{}{"message": msg},
	})
	if err != nil {
		t.Fatalf("telegram dispatch failed: %v", err)
	}
	if last, _ := mockTg.LastMessage(); last.Text != escaped {
		t.Errorf("telegram text must be escaped for parse_mode=HTML, got: %s", last.Text)
	}
}
