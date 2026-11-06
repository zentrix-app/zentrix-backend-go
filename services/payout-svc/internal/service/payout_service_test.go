package service_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/blockchain"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/testutil"
)

type mockPublisher struct {
	mu              sync.Mutex
	publishedEvents []string
}

func (m *mockPublisher) Publish(ctx context.Context, topic string, key string, payload []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.publishedEvents = append(m.publishedEvents, string(payload))
	return nil
}

func (m *mockPublisher) Close() error { return nil }

func (m *mockPublisher) getEvents() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := make([]string, len(m.publishedEvents))
	copy(cp, m.publishedEvents)
	return cp
}

func TestPayoutService_Lifecycle(t *testing.T) {
	mockChain := blockchain.NewMockChainClient(nil)
	pub := &mockPublisher{}
	mockRepo := testutil.NewMockPayoutRepository()

	payoutSvc := service.NewPayoutService(
		mockRepo,
		mockChain,
		pub,
		"withdrawals-status-updated",
		"notification-events",
		15,
		2*time.Hour,
		nil,
	)
	req := &entity.WithdrawalRequestEvent{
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

	// Verify status in repository
	payout, err := mockRepo.FindByID(context.Background(), req.WithdrawalID)
	if err != nil {
		t.Fatalf("failed to find payout in repository: %v", err)
	}
	if payout.Status != contracts.WithdrawalStatusConfirmed {
		t.Errorf("expected status CONFIRMED in repository, got: %s", payout.Status)
	}

	// 4. Verify notification event was published with proper recipient
	var foundReceipt bool
	for _, p := range pub.getEvents() {
		if strings.Contains(p, "PAYOUT_RECEIPT") && strings.Contains(p, "trader@gmail.com") {
			foundReceipt = true
			break
		}
	}
	if !foundReceipt {
		t.Errorf("expected PAYOUT_RECEIPT event with recipient trader@gmail.com, got events: %v", pub.getEvents())
	}
}

func TestPayoutService_Idempotency_DuplicateRequest(t *testing.T) {
	mockChain := blockchain.NewMockChainClient(nil)
	pub := &mockPublisher{}
	mockRepo := testutil.NewMockPayoutRepository()

	payoutSvc := service.NewPayoutService(
		mockRepo,
		mockChain,
		pub,
		"withdrawals-status-updated",
		"notification-events",
		15,
		2*time.Hour,
		nil,
	)

	req := &entity.WithdrawalRequestEvent{
		WithdrawalID:   uuid.New(),
		TenantID:       uuid.New(),
		TenantUserID:   uuid.New(),
		RecipientEmail: "alice@example.com",
		ToAddress:      "0x1111111111111111111111111111111111111111",
		Amount:         decimal.NewFromFloat(50.0),
		Fee:            decimal.NewFromFloat(0.2),
		ReceiveAmount:  decimal.NewFromFloat(49.8),
		Network:        "BEP20",
	}

	// First broadcast
	if err := payoutSvc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
		t.Fatalf("unexpected error on first broadcast: %v", err)
	}
	if mockChain.GetSendCalls() != 1 {
		t.Fatalf("expected 1 send call, got: %d", mockChain.GetSendCalls())
	}

	// Duplicate request -> should be ignored gracefully
	if err := payoutSvc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
		t.Fatalf("unexpected error on duplicate request: %v", err)
	}
	if mockChain.GetSendCalls() != 1 {
		t.Errorf("expected sendCalls to remain 1 on duplicate, got: %d", mockChain.GetSendCalls())
	}
}

func TestPayoutService_ExistingConfirmedAndNeedsReview(t *testing.T) {
	mockChain := blockchain.NewMockChainClient(nil)
	pub := &mockPublisher{}
	mockRepo := testutil.NewMockPayoutRepository()

	payoutSvc := service.NewPayoutService(
		mockRepo,
		mockChain,
		pub,
		"status",
		"notif",
		15,
		2*time.Hour,
		nil,
	)

	ctx := context.Background()

	// 1. Existing CONFIRMED item
	confirmedID := uuid.New()
	_ = mockRepo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  confirmedID,
		ToAddress:     "0x2222222222222222222222222222222222222222",
		ReceiveAmount: decimal.NewFromFloat(10),
		Status:        contracts.WithdrawalStatusConfirmed,
	})

	err := payoutSvc.ProcessWithdrawalRequest(ctx, &entity.WithdrawalRequestEvent{
		WithdrawalID:  confirmedID,
		ToAddress:     "0x2222222222222222222222222222222222222222",
		ReceiveAmount: decimal.NewFromFloat(10),
	})
	if err != nil {
		t.Errorf("expected nil error for CONFIRMED existing, got: %v", err)
	}
	if mockChain.GetSendCalls() != 0 {
		t.Errorf("expected 0 send calls, got: %d", mockChain.GetSendCalls())
	}

	// 2. Existing NEEDS_REVIEW item
	reviewID := uuid.New()
	_ = mockRepo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  reviewID,
		ToAddress:     "0x3333333333333333333333333333333333333333",
		ReceiveAmount: decimal.NewFromFloat(20),
		Status:        contracts.WithdrawalStatusNeedsReview,
	})

	err = payoutSvc.ProcessWithdrawalRequest(ctx, &entity.WithdrawalRequestEvent{
		WithdrawalID:  reviewID,
		ToAddress:     "0x3333333333333333333333333333333333333333",
		ReceiveAmount: decimal.NewFromFloat(20),
	})
	if err != nil {
		t.Errorf("expected nil error for NEEDS_REVIEW existing, got: %v", err)
	}
	if mockChain.GetSendCalls() != 0 {
		t.Errorf("expected 0 send calls for NEEDS_REVIEW, got: %d", mockChain.GetSendCalls())
	}
}

func TestPayoutService_TimeoutToNeedsReview(t *testing.T) {
	mockChain := blockchain.NewMockChainClient(nil)
	pub := &mockPublisher{}
	mockRepo := testutil.NewMockPayoutRepository()

	payoutSvc := service.NewPayoutService(
		mockRepo,
		mockChain,
		pub,
		"status",
		"notif",
		15,
		2*time.Hour,
		nil,
	)

	ctx := context.Background()
	withdrawalID := uuid.New()
	_ = mockRepo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  withdrawalID,
		ToAddress:     "0x4444444444444444444444444444444444444444",
		ReceiveAmount: decimal.NewFromFloat(30),
		TxHash:        "0xabcdef123456",
		Status:        contracts.WithdrawalStatusBroadcast,
		BroadcastAt:   time.Now().UTC().Add(-3 * time.Hour), // 3 hours ago > 2 hours timeout
		UpdatedAt:     time.Now().UTC().Add(-3 * time.Hour),
	})

	payoutSvc.CheckPendingConfirmations(ctx)

	item, err := mockRepo.FindByID(ctx, withdrawalID)
	if err != nil {
		t.Fatalf("failed to find payout: %v", err)
	}
	if item.Status != contracts.WithdrawalStatusNeedsReview {
		t.Errorf("expected status %s, got: %s", contracts.WithdrawalStatusNeedsReview, item.Status)
	}
	if payoutSvc.GetTrackedCount() != 0 {
		t.Errorf("expected 0 pending broadcast payouts after timeout, got: %d", payoutSvc.GetTrackedCount())
	}
}

func TestPayoutService_RetryPayout(t *testing.T) {
	mockChain := blockchain.NewMockChainClient(nil)
	pub := &mockPublisher{}
	mockRepo := testutil.NewMockPayoutRepository()

	payoutSvc := service.NewPayoutService(
		mockRepo,
		mockChain,
		pub,
		"status",
		"notif",
		15,
		2*time.Hour,
		nil,
	)

	ctx := context.Background()

	// 1. Retry non-existent -> ErrPayoutNotFound
	err := payoutSvc.RetryPayout(ctx, uuid.New())
	if !errors.Is(err, repository.ErrPayoutNotFound) {
		t.Errorf("expected ErrPayoutNotFound, got: %v", err)
	}

	// 2. Retry CONFIRMED -> error
	confirmedID := uuid.New()
	_ = mockRepo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  confirmedID,
		Status:        contracts.WithdrawalStatusConfirmed,
		ReceiveAmount: decimal.NewFromFloat(10),
	})
	if err := payoutSvc.RetryPayout(ctx, confirmedID); err == nil || !strings.Contains(err.Error(), "already confirmed") {
		t.Errorf("expected already confirmed error, got: %v", err)
	}

	// 3. Retry BROADCAST -> error
	broadcastID := uuid.New()
	_ = mockRepo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  broadcastID,
		Status:        contracts.WithdrawalStatusBroadcast,
		ReceiveAmount: decimal.NewFromFloat(10),
	})
	if err := payoutSvc.RetryPayout(ctx, broadcastID); err == nil || !strings.Contains(err.Error(), "currently broadcasting") {
		t.Errorf("expected currently broadcasting error, got: %v", err)
	}

	// 4. Retry FAILED -> succeeds
	failedID := uuid.New()
	_ = mockRepo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  failedID,
		ToAddress:     "0x5555555555555555555555555555555555555555",
		ReceiveAmount: decimal.NewFromFloat(15),
		Status:        contracts.WithdrawalStatusFailed,
	})
	if err := payoutSvc.RetryPayout(ctx, failedID); err != nil {
		t.Fatalf("expected successful retry of FAILED payout, got: %v", err)
	}
	item, _ := mockRepo.FindByID(ctx, failedID)
	if item.Status != contracts.WithdrawalStatusBroadcast {
		t.Errorf("expected status BROADCAST after retry, got: %s", item.Status)
	}

	// 5. Retry NEEDS_REVIEW -> succeeds
	reviewID := uuid.New()
	_ = mockRepo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  reviewID,
		ToAddress:     "0x6666666666666666666666666666666666666666",
		ReceiveAmount: decimal.NewFromFloat(25),
		Status:        contracts.WithdrawalStatusNeedsReview,
	})
	if err := payoutSvc.RetryPayout(ctx, reviewID); err != nil {
		t.Fatalf("expected successful retry of NEEDS_REVIEW payout, got: %v", err)
	}
	item, _ = mockRepo.FindByID(ctx, reviewID)
	if item.Status != contracts.WithdrawalStatusBroadcast {
		t.Errorf("expected status BROADCAST after retry, got: %s", item.Status)
	}
}

func TestPayoutService_GetPayoutStatus(t *testing.T) {
	mockRepo := testutil.NewMockPayoutRepository()
	payoutSvc := service.NewPayoutService(mockRepo, nil, nil, "", "", 15, 2*time.Hour, nil)

	ctx := context.Background()

	// Missing ID
	_, err := payoutSvc.GetPayoutStatus(ctx, uuid.New())
	if !errors.Is(err, repository.ErrPayoutNotFound) {
		t.Errorf("expected ErrPayoutNotFound, got: %v", err)
	}

	// Existing ID
	id := uuid.New()
	_ = mockRepo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  id,
		Status:        contracts.WithdrawalStatusBroadcast,
		ReceiveAmount: decimal.NewFromFloat(100),
	})

	item, err := payoutSvc.GetPayoutStatus(ctx, id)
	if err != nil {
		t.Fatalf("expected success, got: %v", err)
	}
	if item.WithdrawalID != id {
		t.Errorf("expected ID %s, got: %s", id, item.WithdrawalID)
	}
}

func TestPayoutService_ConcurrentSigningProtection(t *testing.T) {
	mockChain := blockchain.NewMockChainClient(nil)
	mockChain.SetRejectConcurrent(true) // Will reject if concurrent inFlight > 1
	pub := &mockPublisher{}
	mockRepo := testutil.NewMockPayoutRepository()

	payoutSvc := service.NewPayoutService(
		mockRepo,
		mockChain,
		pub,
		"status",
		"notif",
		15,
		2*time.Hour,
		nil,
	)

	// 1. Concurrent requests with different IDs -> all should serialize cleanly through signingMu
	const numGoroutines = 25
	var wg sync.WaitGroup
	errCh := make(chan error, numGoroutines)

	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := &entity.WithdrawalRequestEvent{
				WithdrawalID:  uuid.New(),
				ToAddress:     "0x7777777777777777777777777777777777777777",
				ReceiveAmount: decimal.NewFromFloat(10),
			}
			if err := payoutSvc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
				errCh <- err
			}
		}()
	}

	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Errorf("unexpected error during concurrent requests: %v", err)
	}

	if mockChain.GetSendCalls() != numGoroutines {
		t.Errorf("expected %d send calls, got: %d", numGoroutines, mockChain.GetSendCalls())
	}
	if mockChain.GetCurrentNonce() != uint64(numGoroutines) {
		t.Errorf("expected nonce %d, got: %d", numGoroutines, mockChain.GetCurrentNonce())
	}

	// 2. Concurrent duplicate requests with the same ID -> exactly 1 should broadcast
	duplicateID := uuid.New()
	dupErrCh := make(chan error, numGoroutines)
	initialSendCalls := mockChain.GetSendCalls()

	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := &entity.WithdrawalRequestEvent{
				WithdrawalID:  duplicateID,
				ToAddress:     "0x8888888888888888888888888888888888888888",
				ReceiveAmount: decimal.NewFromFloat(20),
			}
			if err := payoutSvc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
				dupErrCh <- err
			}
		}()
	}

	wg.Wait()
	close(dupErrCh)

	for err := range dupErrCh {
		t.Errorf("unexpected error during duplicate concurrent requests: %v", err)
	}

	if mockChain.GetSendCalls() != initialSendCalls+1 {
		t.Errorf("expected exactly 1 additional send call for duplicate ID, got %d", mockChain.GetSendCalls()-initialSendCalls)
	}
}
