package contracts

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNotificationEventSerialization(t *testing.T) {
	evt := NotificationEvent{
		ID:        "notif-123",
		Channel:   ChannelEmail,
		Template:  TemplateWalletOtp,
		Recipient: "trader@example.com",
		Subject:   "Verification Code",
		Data: map[string]interface{}{
			"otp": "123456",
		},
		CreatedAt: "2026-11-02T00:00:00Z",
	}

	bytes, err := json.Marshal(evt)
	require.NoError(t, err)

	var unmarshaled NotificationEvent
	err = json.Unmarshal(bytes, &unmarshaled)
	require.NoError(t, err)

	assert.Equal(t, evt.ID, unmarshaled.ID)
	assert.Equal(t, evt.Channel, unmarshaled.Channel)
	assert.Equal(t, evt.Template, unmarshaled.Template)
	assert.Equal(t, evt.Recipient, unmarshaled.Recipient)
	assert.Equal(t, "123456", unmarshaled.Data["otp"])
}
