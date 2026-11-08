package contracts

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWithdrawalRequestEventSerialization(t *testing.T) {
	req := WithdrawalRequestEvent{
		WithdrawalID:   uuid.New(),
		TenantID:       uuid.New(),
		TenantUserID:   uuid.New(),
		RecipientEmail: "user@example.com",
		ToAddress:      "0x1234567890abcdef1234567890abcdef12345678",
		Amount:         decimal.NewFromFloat(100.5),
		Fee:            decimal.NewFromFloat(0.2),
		ReceiveAmount:  decimal.NewFromFloat(100.3),
		Network:        "BEP20",
		IdempotencyKey: "idem-key-1",
	}

	bytes, err := json.Marshal(req)
	require.NoError(t, err)

	var unmarshaled WithdrawalRequestEvent
	err = json.Unmarshal(bytes, &unmarshaled)
	require.NoError(t, err)

	assert.Equal(t, req.WithdrawalID, unmarshaled.WithdrawalID)
	assert.Equal(t, req.RecipientEmail, unmarshaled.RecipientEmail)
	assert.True(t, req.Amount.Equal(unmarshaled.Amount))
	assert.True(t, req.ReceiveAmount.Equal(unmarshaled.ReceiveAmount))
}

func TestWithdrawalStatusUpdateEventSerialization(t *testing.T) {
	txHash := "0xabcdef"
	block := int64(123456)
	event := WithdrawalStatusUpdateEvent{
		WithdrawalID: uuid.New(),
		Status:       "CONFIRMED",
		TxHash:       &txHash,
		BlockNumber:  &block,
		UpdatedAt:    time.Now().Truncate(time.Second),
	}

	bytes, err := json.Marshal(event)
	require.NoError(t, err)

	var unmarshaled WithdrawalStatusUpdateEvent
	err = json.Unmarshal(bytes, &unmarshaled)
	require.NoError(t, err)

	assert.Equal(t, event.WithdrawalID, unmarshaled.WithdrawalID)
	assert.Equal(t, event.Status, unmarshaled.Status)
	assert.Equal(t, txHash, *unmarshaled.TxHash)
	assert.Equal(t, block, *unmarshaled.BlockNumber)
}
