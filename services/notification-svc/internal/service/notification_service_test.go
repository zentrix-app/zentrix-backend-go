package service_test

import (
	"context"
	"strings"
	"testing"

	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/domain"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
)

func TestNotificationService_WalletOtpEmail(t *testing.T) {
	mockSender := service.NewMockEmailSender(nil)
	notifSvc := service.NewNotificationService(mockSender, nil)

	event := &domain.NotificationEvent{
		ID:        "evt-001",
		Channel:   domain.ChannelEmail,
		Template:  domain.TemplateWalletOtp,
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

	if len(mockSender.SentMails) != 1 {
		t.Fatalf("expected 1 sent mail, got: %d", len(mockSender.SentMails))
	}

	record := mockSender.SentMails[0]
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
	mockSender := service.NewMockEmailSender(nil)
	notifSvc := service.NewNotificationService(mockSender, nil)

	event := &domain.NotificationEvent{
		ID:        "evt-002",
		Channel:   domain.ChannelEmail,
		Template:  domain.TemplatePayoutReceipt,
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

	if len(mockSender.SentMails) != 1 {
		t.Fatalf("expected 1 sent mail, got: %d", len(mockSender.SentMails))
	}

	record := mockSender.SentMails[0]
	if !strings.Contains(record.HTMLBody, "399.800000") {
		t.Errorf("expected HTML body to contain receive amount")
	}
	if !strings.Contains(record.HTMLBody, "0x9c1fe2a4") {
		t.Errorf("expected HTML body to contain txHash")
	}
}

func TestSMTPEmailSender_EmptyRecipient(t *testing.T) {
	smtpSender := service.NewSMTPEmailSender("localhost", "25", "user", "pass", "no-reply@zentrix.com", "Zentrix", nil)
	err := smtpSender.SendEmail(context.Background(), "", "Test Subject", "<p>Hello</p>", "Hello")
	if err == nil {
		t.Fatalf("expected error sending to empty recipient, got nil")
	}
	if !strings.Contains(err.Error(), "recipient email address cannot be empty") {
		t.Errorf("unexpected error message: %v", err)
	}
}
