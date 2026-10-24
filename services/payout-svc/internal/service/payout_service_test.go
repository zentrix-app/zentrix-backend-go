package service_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/blockchain"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/domain"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/service"
)

type mockPublisher struct {
	publishedEvents []string
}

func (m *mockPublisher) Publish(ctx context.Context, topic string, key string, payload []byte) error {
	m.publishedEvents = append(m.publishedEvents, string(payload))
	return nil
}

func (m *mockPublisher) Close() error { return nil }

func TestPayoutService_Lifecycle(t *testing.T) {
	mockChain := blockchain.NewMockChainClient(nil)
	pub := &mockPublisher{}

	payoutSvc := service.NewPayoutService(
		nil,
		mockChain,
		pub,
		"withdrawals-status-updated",
		"notification-events",
		15,
		2*time.Hour,
		nil,
	)
	req := &domain.WithdrawalRequestEvent{
		WithdrawalID:   uuid.New(),
		TenantID:       uuid.New(),
		TenantUserID:   uuid.New(),
		RecipientEmail: "trader@gmail.com",
		ToAddress:      "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed",
		Amount:         decimal.NewFromFloat(100.0),
		Fee:            decimal.NewFromFloat(0.2),
		ReceiveAmount:  decimal.NewFromFloat(99.8),
		Network:        "BEP20",
		IdempotencyKey: "idem-001",
	}

	// 1. Process Request -> should broadcast and register
	err := payoutSvc.ProcessWithdrawalRequest(context.Background(), req)
	if err != nil {
		t.Fatalf("expected no error processing withdrawal, got: %v", err)
	}

	if payoutSvc.GetTrackedCount() != 1 {
		t.Fatalf("expected 1 tracked payout, got: %d", payoutSvc.GetTrackedCount())
	}

	// 2. First confirmation check: Not yet 15 blocks
	payoutSvc.CheckPendingConfirmations(context.Background())
	if payoutSvc.GetTrackedCount() != 1 {
		t.Errorf("expected payout to still be pending confirmation")
	}

	// 3. Fast-forward blocks to 15+ confirmations
	mockChain.AdvanceBlocks(20)
	payoutSvc.CheckPendingConfirmations(context.Background())

	if payoutSvc.GetTrackedCount() != 0 {
		t.Errorf("expected payout to be confirmed and removed from tracked queue")
	}

	// 4. Verify notification event was published with proper recipient
	var foundReceipt bool
	for _, p := range pub.publishedEvents {
		if strings.Contains(p, "PAYOUT_RECEIPT") && strings.Contains(p, "trader@gmail.com") {
			foundReceipt = true
			break
		}
	}
	if !foundReceipt {
		t.Errorf("expected PAYOUT_RECEIPT event with recipient trader@gmail.com, got events: %v", pub.publishedEvents)
	}
}
