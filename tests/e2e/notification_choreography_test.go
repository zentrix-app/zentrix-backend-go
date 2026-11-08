package e2e_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/tests/e2e/harness"
)

func TestChoreography_NotificationMultiChannelDispatch(t *testing.T) {
	h := harness.NewE2EHarness()
	ctx := context.Background()

	// 1. Email OTP Notification
	emailNotif := &contracts.NotificationEvent{
		ID:        "email_otp_" + uuid.New().String(),
		Channel:   contracts.ChannelEmail,
		Template:  contracts.TemplateWalletOtp,
		Recipient: "user@zentrix.local",
		Subject:   "Your Zentrix Wallet OTP",
		Data: map[string]interface{}{
			"otp_code": "123456",
			"expires":  "15m",
		},
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	ePl, _ := json.Marshal(emailNotif)
	_ = h.Bus.Publish(ctx, contracts.TopicNotificationEvents, emailNotif.ID, ePl)

	// 2. Telegram Alert Notification
	telegramNotif := &contracts.NotificationEvent{
		ID:        "tg_alert_" + uuid.New().String(),
		Channel:   contracts.ChannelTelegram,
		Template:  contracts.TemplateAdminAlert,
		Recipient: "-1001234567890",
		Subject:   "High Value Payout Alert",
		Data: map[string]interface{}{
			"amount": "10000.00",
		},
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	tPl, _ := json.Marshal(telegramNotif)
	_ = h.Bus.Publish(ctx, contracts.TopicNotificationEvents, telegramNotif.ID, tPl)

	// Wait for delivery
	if _, err := h.WaitForMessages(contracts.TopicNotificationEvents, 2, 1*time.Second); err != nil {
		t.Fatal(err)
	}

	time.Sleep(50 * time.Millisecond)

	if h.Notification.GetDeliveredCount() != 2 {
		t.Errorf("expected 2 distinct channel notifications delivered, got %d", h.Notification.GetDeliveredCount())
	}

	deliveredEmail := h.Notification.GetNotification(emailNotif.ID)
	if deliveredEmail == nil || deliveredEmail.Channel != contracts.ChannelEmail {
		t.Errorf("expected delivered email notification")
	}

	deliveredTg := h.Notification.GetNotification(telegramNotif.ID)
	if deliveredTg == nil || deliveredTg.Channel != contracts.ChannelTelegram {
		t.Errorf("expected delivered telegram notification")
	}
}

func TestChoreography_NotificationIdempotencyDeduplication(t *testing.T) {
	h := harness.NewE2EHarness()
	ctx := context.Background()

	notifID := "dedup_" + uuid.New().String()
	event := &contracts.NotificationEvent{
		ID:        notifID,
		Channel:   contracts.ChannelEmail,
		Template:  contracts.TemplateWalletOtp,
		Recipient: "dedup@zentrix.local",
		Data: map[string]interface{}{
			"otp_code": "888999",
		},
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	pl, _ := json.Marshal(event)

	// Simulate Kafka at-least-once duplicate redelivery (20 times concurrently)
	redeliveryCount := 20
	var wg sync.WaitGroup
	wg.Add(redeliveryCount)

	for i := 0; i < redeliveryCount; i++ {
		go func() {
			defer wg.Done()
			_ = h.Bus.Publish(ctx, contracts.TopicNotificationEvents, notifID, pl)
		}()
	}
	wg.Wait()

	time.Sleep(50 * time.Millisecond)

	// Must be delivered exactly ONCE due to Redis/Memory idempotency deduplication
	if h.Notification.GetDeliveredCount() != 1 {
		t.Errorf("expected exactly 1 delivered notification after %d duplicates, got %d", redeliveryCount, h.Notification.GetDeliveredCount())
	}
}
