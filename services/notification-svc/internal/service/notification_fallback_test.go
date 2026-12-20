package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/idempotency"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/sender"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
)

func TestNotificationService_DiscordAndFallback(t *testing.T) {
	ctx := context.Background()

	t.Run("ChannelDiscord dispatches via WebhookSender", func(t *testing.T) {
		emailMock := sender.NewMockEmailSender(nil)
		whMock := sender.NewMockWebhookSender(nil)
		dedup := idempotency.NewInMemoryDeduplicator(time.Hour, time.Minute)
		t.Cleanup(func() { _ = dedup.Close() })

		svc := service.NewNotificationService(emailMock, nil, dedup, "", nil)
		svc.SetAdminAlertConfig(whMock, "ops@zentrix.io")

		err := svc.ProcessNotification(ctx, &contracts.NotificationEvent{
			ID:       "evt-discord-1",
			Channel:  contracts.ChannelDiscord,
			Template: contracts.TemplateAdminAlert,
			Data: map[string]interface{}{
				"severity": "HIGH",
				"reason":   "Hot wallet low balance",
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(whMock.SentMessages()) != 1 {
			t.Fatalf("expected 1 webhook message, got %d", len(whMock.SentMessages()))
		}
		if len(emailMock.GetSentMails()) != 0 {
			t.Fatalf("expected 0 fallback emails, got %d", len(emailMock.GetSentMails()))
		}
	})

	t.Run("ChannelTelegram falls back to WebhookSender when Telegram fails", func(t *testing.T) {
		emailMock := sender.NewMockEmailSender(nil)
		tgMock := sender.NewMockTelegramSender(nil)
		tgMock.SetError(errors.New("telegram bot frozen"))
		whMock := sender.NewMockWebhookSender(nil)
		dedup := idempotency.NewInMemoryDeduplicator(time.Hour, time.Minute)
		t.Cleanup(func() { _ = dedup.Close() })

		svc := service.NewNotificationService(emailMock, tgMock, dedup, "12345", nil)
		svc.SetAdminAlertConfig(whMock, "ops@zentrix.io")

		err := svc.ProcessNotification(ctx, &contracts.NotificationEvent{
			ID:       "evt-tg-fallback-wh",
			Channel:  contracts.ChannelTelegram,
			Template: contracts.TemplateAdminAlert,
			Data: map[string]interface{}{
				"severity": "CRITICAL",
				"reason":   "Payout stuck",
			},
		})
		if err != nil {
			t.Fatalf("expected fallback to succeed, got error: %v", err)
		}
		if len(whMock.SentMessages()) != 1 {
			t.Fatalf("expected 1 webhook fallback message, got %d", len(whMock.SentMessages()))
		}
	})

	t.Run("ChannelTelegram falls back to EmailSender when Telegram and Webhook both fail", func(t *testing.T) {
		emailMock := sender.NewMockEmailSender(nil)
		tgMock := sender.NewMockTelegramSender(nil)
		tgMock.SetError(errors.New("telegram bot frozen"))
		whMock := sender.NewMockWebhookSender(nil)
		whMock.SetError(true, errors.New("discord 503"))
		dedup := idempotency.NewInMemoryDeduplicator(time.Hour, time.Minute)
		t.Cleanup(func() { _ = dedup.Close() })

		svc := service.NewNotificationService(emailMock, tgMock, dedup, "12345", nil)
		svc.SetAdminAlertConfig(whMock, "ops@zentrix.io")

		err := svc.ProcessNotification(ctx, &contracts.NotificationEvent{
			ID:       "evt-tg-fallback-email",
			Channel:  contracts.ChannelTelegram,
			Template: contracts.TemplateAdminAlert,
			Data: map[string]interface{}{
				"severity": "CRITICAL",
				"reason":   "Payout stuck",
			},
		})
		if err != nil {
			t.Fatalf("expected email fallback to succeed, got error: %v", err)
		}
		emails := emailMock.GetSentMails()
		if len(emails) != 1 || emails[0].To != "ops@zentrix.io" {
			t.Fatalf("expected 1 fallback email to ops@zentrix.io, got %+v", emails)
		}
	})

	t.Run("ChannelAdminAlert routes Webhook first, then Telegram, then Email", func(t *testing.T) {
		emailMock := sender.NewMockEmailSender(nil)
		tgMock := sender.NewMockTelegramSender(nil)
		whMock := sender.NewMockWebhookSender(nil)
		whMock.SetError(true, errors.New("webhook down"))
		dedup := idempotency.NewInMemoryDeduplicator(time.Hour, time.Minute)
		t.Cleanup(func() { _ = dedup.Close() })

		svc := service.NewNotificationService(emailMock, tgMock, dedup, "12345", nil)
		svc.SetAdminAlertConfig(whMock, "ops@zentrix.io")

		err := svc.ProcessNotification(ctx, &contracts.NotificationEvent{
			ID:       "evt-admin-alert-chain",
			Channel:  contracts.ChannelAdminAlert,
			Template: contracts.TemplateAdminAlert,
			Data: map[string]interface{}{
				"severity": "HIGH",
				"reason":   "Payout review needed",
			},
		})
		if err != nil {
			t.Fatalf("expected telegram fallback to succeed, got error: %v", err)
		}
		if len(tgMock.GetSentMessages()) != 1 {
			t.Fatalf("expected 1 telegram fallback message, got %d", len(tgMock.GetSentMessages()))
		}
	})
}
