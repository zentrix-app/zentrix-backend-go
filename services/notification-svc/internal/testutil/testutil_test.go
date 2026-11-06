package testutil

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
)

func TestMockSenders(t *testing.T) {
	senders := NewMockSenders()
	ctx := context.Background()

	// Test Email sending
	err := senders.SendEmail(ctx, "test@zentrix.io", "Subject", "<p>Body</p>", "Body")
	require.NoError(t, err)

	rec, err := senders.WaitForEmail(500 * time.Millisecond)
	require.NoError(t, err)
	assert.Equal(t, "test@zentrix.io", rec.To)
	assert.Equal(t, "Subject", rec.Subject)

	// Test Telegram sending
	err = senders.SendMessage(ctx, "-100123", "Alert text")
	require.NoError(t, err)

	tgRec, err := senders.WaitForTelegram(500 * time.Millisecond)
	require.NoError(t, err)
	assert.Equal(t, "-100123", tgRec.ChatID)
	assert.Equal(t, "Alert text", tgRec.Text)

	// Test Reset
	senders.Reset()
	assert.Empty(t, senders.Email.GetSentMails())
	assert.Empty(t, senders.Telegram.GetSentMessages())
}

func TestMockSubscriber(t *testing.T) {
	sub := NewMockSubscriber()
	ctx := context.Background()

	var receivedKey string
	var receivedPayload []byte
	handler := func(ctx context.Context, key string, payload []byte) error {
		receivedKey = key
		receivedPayload = payload
		return nil
	}

	err := sub.Subscribe(ctx, "test-topic", "test-group", handler)
	require.NoError(t, err)
	assert.True(t, sub.IsSubscribed())
	assert.Equal(t, "test-topic", sub.Topic())
	assert.Equal(t, "test-group", sub.GroupID())

	event := ValidWalletOtpEvent("evt-123", "654321")
	err = sub.DeliverEvent(ctx, event)
	require.NoError(t, err)
	assert.Equal(t, "evt-123", receivedKey)
	assert.Contains(t, string(receivedPayload), "654321")
	assert.Equal(t, 1, sub.DeliveredCount())

	err = sub.Close()
	require.NoError(t, err)
	assert.False(t, sub.IsSubscribed())
}

func TestFixtures(t *testing.T) {
	otp := ValidWalletOtpEvent("", "")
	assert.Equal(t, contracts.ChannelEmail, otp.Channel)
	assert.Equal(t, contracts.TemplateWalletOtp, otp.Template)

	payout := ValidPayoutReceiptEvent("", "")
	assert.Equal(t, contracts.ChannelEmail, payout.Channel)
	assert.Equal(t, contracts.TemplatePayoutReceipt, payout.Template)

	adminTg := ValidAdminAlertTelegramEvent("", "", "")
	assert.Equal(t, contracts.ChannelTelegram, adminTg.Channel)
	assert.Equal(t, contracts.TemplateAdminAlert, adminTg.Template)

	adminEmail := ValidAdminAlertEmailEvent("", "", "")
	assert.Equal(t, contracts.ChannelEmail, adminEmail.Channel)
	assert.Equal(t, contracts.TemplateAdminAlert, adminEmail.Template)

	jsonBytes := MustJSON(otp)
	assert.NotEmpty(t, jsonBytes)

	malformed := MalformedPayloads()
	assert.Len(t, malformed, 6)
}
