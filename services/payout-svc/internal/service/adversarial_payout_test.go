package service_test

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/blockchain"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/testutil"
)

// idempotencyDelayedMockChain wraps MockChainClient to introduce artificial latency
// in SendToken, widening the concurrency window to stress-test lock contention.
type idempotencyDelayedMockChain struct {
	*blockchain.MockChainClient
	delay time.Duration
}

func newIdempotencyDelayedMockChain(delay time.Duration) *idempotencyDelayedMockChain {
	base := blockchain.NewMockChainClient(nil)
	base.SetRejectConcurrent(true)
	return &idempotencyDelayedMockChain{
		MockChainClient: base,
		delay:           delay,
	}
}

func (d *idempotencyDelayedMockChain) SendToken(ctx context.Context, toAddress string, amount decimal.Decimal) (string, error) {
	if d.delay > 0 {
		time.Sleep(d.delay)
	}
	return d.MockChainClient.SendToken(ctx, toAddress, amount)
}

// idempotencyFailingMockChain allows toggling SendToken failures to verify error recovery semantics.
type idempotencyFailingMockChain struct {
	*blockchain.MockChainClient
	failNext atomic.Bool
}

func newIdempotencyFailingMockChain() *idempotencyFailingMockChain {
	base := blockchain.NewMockChainClient(nil)
	base.SetRejectConcurrent(true)
	return &idempotencyFailingMockChain{
		MockChainClient: base,
	}
}

func (f *idempotencyFailingMockChain) SendToken(ctx context.Context, toAddress string, amount decimal.Decimal) (string, error) {
	if f.failNext.Load() {
		return "", fmt.Errorf("simulated network outage on EVM node RPC")
	}
	return f.MockChainClient.SendToken(ctx, toAddress, amount)
}

// TestAdversarial_ConcurrentDuplicateRequests_50Goroutines empirically proves:
// 1. 50 concurrent goroutines delivering the EXACT SAME withdrawal request simultaneously
// 2. SendToken is invoked exactly ONCE (with zero EVM nonce collision)
// 3. Exactly 1 record is created in repository with status BROADCAST
// 4. All 50 goroutines receive a successful (nil error) response
func TestAdversarial_ConcurrentDuplicateRequests_50Goroutines(t *testing.T) {
	mockChain := blockchain.NewMockChainClient(nil)
	mockChain.SetRejectConcurrent(true) // Immediate error if concurrent SendToken occurs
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

	const concurrency = 50
	withdrawalID := uuid.New()
	tenantID := uuid.New()
	tenantUserID := uuid.New()

	req := &entity.WithdrawalRequestEvent{
		WithdrawalID:   withdrawalID,
		TenantID:       tenantID,
		TenantUserID:   tenantUserID,
		RecipientEmail: "trader-adversarial@zentrix.io",
		ToAddress:      "0xAb5801a7D398351b8bE11C439e05C5B3259aeC9B",
		Amount:         decimal.NewFromFloat(500.0),
		Fee:            decimal.NewFromFloat(1.0),
		ReceiveAmount:  decimal.NewFromFloat(499.0),
		Network:        contracts.NetworkBEP20,
		IdempotencyKey: fmt.Sprintf("idem-%s", withdrawalID),
	}

	startBarrier := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, concurrency)

	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startBarrier // Synchronize all 50 goroutines to trigger at the exact same instant

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			if err := payoutSvc.ProcessWithdrawalRequest(ctx, req); err != nil {
				errCh <- err
			}
		}()
	}

	// Release all 50 goroutines simultaneously
	close(startBarrier)
	wg.Wait()
	close(errCh)

	// 1. Assert: All goroutines received nil error
	for err := range errCh {
		t.Errorf("expected nil error for duplicate delivery, got: %v", err)
	}

	// 2. Assert: SendToken was invoked exactly ONCE
	sendCalls := mockChain.GetSendCalls()
	if sendCalls != 1 {
		t.Fatalf("CRITICAL FAILURE: SendToken invoked %d times instead of exactly 1", sendCalls)
	}

	// 3. Assert: Nonce was incremented exactly ONCE
	if nonce := mockChain.GetCurrentNonce(); nonce != 1 {
		t.Fatalf("CRITICAL FAILURE: EVM Nonce is %d, expected 1", nonce)
	}

	// 4. Assert: Exactly 1 record created in repository with status BROADCAST
	allPayouts := mockRepo.GetAll()
	if len(allPayouts) != 1 {
		t.Fatalf("expected exactly 1 record in repository, got %d", len(allPayouts))
	}

	record, exists := allPayouts[withdrawalID]
	if !exists {
		t.Fatalf("record with withdrawal_id %s was not found in repository", withdrawalID)
	}

	if record.Status != contracts.WithdrawalStatusBroadcast {
		t.Errorf("expected status %s in repository, got: %s", contracts.WithdrawalStatusBroadcast, record.Status)
	}

	if record.TxHash == "" {
		t.Errorf("expected non-empty TxHash in repository record")
	}

	if !record.ReceiveAmount.Equal(decimal.NewFromFloat(499.0)) {
		t.Errorf("expected receive amount 499.0, got: %s", record.ReceiveAmount.String())
	}
}

// TestAdversarial_ConcurrentDuplicateRequests_WidenedLatencyWindow simulates a slow blockchain
// network (e.g. 10ms per RPC call) with 100 concurrent goroutines contending on the signing lock.
func TestAdversarial_ConcurrentDuplicateRequests_WidenedLatencyWindow(t *testing.T) {
	delayedChain := newIdempotencyDelayedMockChain(10 * time.Millisecond)
	pub := &mockPublisher{}
	mockRepo := testutil.NewMockPayoutRepository()

	payoutSvc := service.NewPayoutService(
		mockRepo,
		delayedChain,
		pub,
		"withdrawals-status-updated",
		"notification-events",
		15,
		2*time.Hour,
		nil,
	)

	const concurrency = 100
	withdrawalID := uuid.New()

	req := &entity.WithdrawalRequestEvent{
		WithdrawalID:  withdrawalID,
		ToAddress:     "0x1234567890123456789012345678901234567890",
		Amount:        decimal.NewFromFloat(100.0),
		Fee:           decimal.NewFromFloat(0.5),
		ReceiveAmount: decimal.NewFromFloat(99.5),
		Network:       contracts.NetworkBEP20,
	}

	startBarrier := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, concurrency)

	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startBarrier

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			if err := payoutSvc.ProcessWithdrawalRequest(ctx, req); err != nil {
				errCh <- err
			}
		}()
	}

	close(startBarrier)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Errorf("unexpected error under slow chain latency: %v", err)
	}

	if sendCalls := delayedChain.GetSendCalls(); sendCalls != 1 {
		t.Fatalf("expected exactly 1 SendToken invocation under 100 contenders, got: %d", sendCalls)
	}

	allPayouts := mockRepo.GetAll()
	if len(allPayouts) != 1 {
		t.Fatalf("expected 1 record in repository, got: %d", len(allPayouts))
	}
	if allPayouts[withdrawalID].Status != contracts.WithdrawalStatusBroadcast {
		t.Errorf("expected status BROADCAST, got: %s", allPayouts[withdrawalID].Status)
	}
}

// TestAdversarial_DuplicateRequests_WhenStatusConfirmed tests duplicate deliveries
// when the withdrawal transaction is ALREADY in CONFIRMED status in the database.
// All goroutines must cleanly return nil error, SendToken must NOT be called,
// and the status in the repository must remain CONFIRMED.
func TestAdversarial_DuplicateRequests_WhenStatusConfirmed(t *testing.T) {
	mockChain := blockchain.NewMockChainClient(nil)
	mockChain.SetRejectConcurrent(true)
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

	ctx := context.Background()
	withdrawalID := uuid.New()
	initialTxHash := "0xconfirmed1111111111111111111111111111111111111111111111111111111111"
	confirmedBlock := int64(40000020)

	// Seed repository with an already CONFIRMED payout
	err := mockRepo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:   withdrawalID,
		TenantID:       uuid.New(),
		TenantUserID:   uuid.New(),
		RecipientEmail: "confirmed-user@zentrix.io",
		ToAddress:      "0x8888888888888888888888888888888888888888",
		ReceiveAmount:  decimal.NewFromFloat(250.0),
		TxHash:         initialTxHash,
		Status:         contracts.WithdrawalStatusConfirmed,
		ConfirmedBlock: &confirmedBlock,
		BroadcastAt:    time.Now().UTC().Add(-1 * time.Hour),
		UpdatedAt:      time.Now().UTC().Add(-30 * time.Minute),
	})
	if err != nil {
		t.Fatalf("failed to seed confirmed record: %v", err)
	}

	const concurrency = 50
	req := &entity.WithdrawalRequestEvent{
		WithdrawalID:  withdrawalID,
		ToAddress:     "0x8888888888888888888888888888888888888888",
		ReceiveAmount: decimal.NewFromFloat(250.0),
		Network:       contracts.NetworkBEP20,
	}

	startBarrier := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, concurrency)

	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startBarrier

			if err := payoutSvc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
				errCh <- err
			}
		}()
	}

	close(startBarrier)
	wg.Wait()
	close(errCh)

	// Assert: All 50 goroutines received nil error
	for err := range errCh {
		t.Errorf("expected nil error for duplicate against CONFIRMED, got: %v", err)
	}

	// Assert: SendToken was NEVER called
	if calls := mockChain.GetSendCalls(); calls != 0 {
		t.Fatalf("CRITICAL FAILURE: SendToken invoked %d times on already CONFIRMED payout", calls)
	}

	// Assert: Record status remains CONFIRMED and tx_hash unchanged
	record, err := mockRepo.FindByID(ctx, withdrawalID)
	if err != nil {
		t.Fatalf("failed to query record: %v", err)
	}
	if record.Status != contracts.WithdrawalStatusConfirmed {
		t.Errorf("expected status CONFIRMED, got: %s", record.Status)
	}
	if record.TxHash != initialTxHash {
		t.Errorf("expected TxHash %s, got: %s", initialTxHash, record.TxHash)
	}
}

// TestAdversarial_DuplicateRequests_WhenStatusNeedsReview tests duplicate deliveries
// when the withdrawal transaction is in NEEDS_REVIEW status (e.g. timed out or flagged).
// All goroutines must cleanly return nil error, SendToken must NOT be called,
// and the status in the repository must remain NEEDS_REVIEW.
func TestAdversarial_DuplicateRequests_WhenStatusNeedsReview(t *testing.T) {
	mockChain := blockchain.NewMockChainClient(nil)
	mockChain.SetRejectConcurrent(true)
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

	ctx := context.Background()
	withdrawalID := uuid.New()
	initialTxHash := "0xreview22222222222222222222222222222222222222222222222222222222222"
	reason := "unconfirmed transaction exceeded 2-hour timeout"

	// Seed repository with a NEEDS_REVIEW payout
	err := mockRepo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  withdrawalID,
		ToAddress:     "0x9999999999999999999999999999999999999999",
		ReceiveAmount: decimal.NewFromFloat(75.0),
		TxHash:        initialTxHash,
		Status:        contracts.WithdrawalStatusNeedsReview,
		FailureReason: &reason,
		BroadcastAt:   time.Now().UTC().Add(-3 * time.Hour),
		UpdatedAt:     time.Now().UTC().Add(-1 * time.Hour),
	})
	if err != nil {
		t.Fatalf("failed to seed needs_review record: %v", err)
	}

	const concurrency = 50
	req := &entity.WithdrawalRequestEvent{
		WithdrawalID:  withdrawalID,
		ToAddress:     "0x9999999999999999999999999999999999999999",
		ReceiveAmount: decimal.NewFromFloat(75.0),
		Network:       contracts.NetworkBEP20,
	}

	startBarrier := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, concurrency)

	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startBarrier

			if err := payoutSvc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
				errCh <- err
			}
		}()
	}

	close(startBarrier)
	wg.Wait()
	close(errCh)

	// Assert: All 50 goroutines received nil error
	for err := range errCh {
		t.Errorf("expected nil error for duplicate against NEEDS_REVIEW, got: %v", err)
	}

	// Assert: SendToken was NEVER called
	if calls := mockChain.GetSendCalls(); calls != 0 {
		t.Fatalf("CRITICAL FAILURE: SendToken invoked %d times on NEEDS_REVIEW payout", calls)
	}

	// Assert: Record status remains NEEDS_REVIEW and tx_hash unchanged
	record, err := mockRepo.FindByID(ctx, withdrawalID)
	if err != nil {
		t.Fatalf("failed to query record: %v", err)
	}
	if record.Status != contracts.WithdrawalStatusNeedsReview {
		t.Errorf("expected status NEEDS_REVIEW, got: %s", record.Status)
	}
	if record.TxHash != initialTxHash {
		t.Errorf("expected TxHash %s, got: %s", initialTxHash, record.TxHash)
	}
}

// TestAdversarial_MultiID_ConcurrentBurst tests a realistic high-throughput scenario:
// 10 distinct withdrawal IDs are delivered simultaneously, each having 10 duplicate
// deliveries (total 100 goroutines).
//
// Assertions:
// - All 100 goroutines return nil error
// - Exactly 10 SendToken invocations occur
// - Nonce increases from 1 to 10 with zero gaps and zero collisions
// - Exactly 10 records exist in repository, all with status BROADCAST
func TestAdversarial_MultiID_ConcurrentBurst(t *testing.T) {
	mockChain := blockchain.NewMockChainClient(nil)
	mockChain.SetRejectConcurrent(true)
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

	const numUniqueIDs = 10
	const duplicatesPerID = 10
	totalGoroutines := numUniqueIDs * duplicatesPerID

	withdrawalIDs := make([]uuid.UUID, numUniqueIDs)
	for i := 0; i < numUniqueIDs; i++ {
		withdrawalIDs[i] = uuid.New()
	}

	startBarrier := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, totalGoroutines)

	for i := 0; i < numUniqueIDs; i++ {
		wID := withdrawalIDs[i]
		req := &entity.WithdrawalRequestEvent{
			WithdrawalID:  wID,
			ToAddress:     fmt.Sprintf("0x%040x", i+1),
			ReceiveAmount: decimal.NewFromInt(int64(10 + i)),
			Network:       contracts.NetworkBEP20,
		}

		for d := 0; d < duplicatesPerID; d++ {
			wg.Add(1)
			go func(r *entity.WithdrawalRequestEvent) {
				defer wg.Done()
				<-startBarrier

				if err := payoutSvc.ProcessWithdrawalRequest(context.Background(), r); err != nil {
					errCh <- err
				}
			}(req)
		}
	}

	close(startBarrier)
	wg.Wait()
	close(errCh)

	// 1. Assert: All goroutines returned nil error
	for err := range errCh {
		t.Errorf("unexpected error during multi-ID burst: %v", err)
	}

	// 2. Assert: Exactly numUniqueIDs SendToken calls
	if calls := mockChain.GetSendCalls(); calls != int64(numUniqueIDs) {
		t.Fatalf("expected %d SendToken calls, got %d", numUniqueIDs, calls)
	}

	// 3. Assert: Nonce reached numUniqueIDs
	if nonce := mockChain.GetCurrentNonce(); nonce != uint64(numUniqueIDs) {
		t.Fatalf("expected final nonce %d, got %d", numUniqueIDs, nonce)
	}

	// 4. Assert: Exactly numUniqueIDs in repository, all BROADCAST
	allPayouts := mockRepo.GetAll()
	if len(allPayouts) != numUniqueIDs {
		t.Fatalf("expected %d payouts in repository, got %d", numUniqueIDs, len(allPayouts))
	}

	seenHashes := make(map[string]bool)
	for _, wID := range withdrawalIDs {
		item, exists := allPayouts[wID]
		if !exists {
			t.Errorf("missing payout %s in repository", wID)
			continue
		}
		if item.Status != contracts.WithdrawalStatusBroadcast {
			t.Errorf("expected status BROADCAST for %s, got: %s", wID, item.Status)
		}
		if seenHashes[item.TxHash] {
			t.Errorf("duplicate TxHash detected: %s", item.TxHash)
		}
		seenHashes[item.TxHash] = true
	}
}

// TestAdversarial_SendTokenFailure_DoesNotLeaveOrphanBroadcast tests that if SendToken fails,
// the repository is NOT poisoned with a phantom BROADCAST status, and subsequent retry succeeds.
func TestAdversarial_SendTokenFailure_DoesNotLeaveOrphanBroadcast(t *testing.T) {
	failingChain := newIdempotencyFailingMockChain()
	failingChain.failNext.Store(true) // Cause SendToken to fail
	pub := &mockPublisher{}
	mockRepo := testutil.NewMockPayoutRepository()

	payoutSvc := service.NewPayoutService(
		mockRepo,
		failingChain,
		pub,
		"withdrawals-status-updated",
		"notification-events",
		15,
		2*time.Hour,
		nil,
	)

	wID := uuid.New()
	req := &entity.WithdrawalRequestEvent{
		WithdrawalID:  wID,
		ToAddress:     "0xDeadBeefDeadBeefDeadBeefDeadBeefDeadBeef",
		ReceiveAmount: decimal.NewFromInt(100),
		Network:       contracts.NetworkBEP20,
	}

	// 1. Initial attempt fails
	err := payoutSvc.ProcessWithdrawalRequest(context.Background(), req)
	if err == nil {
		t.Fatalf("expected error from failing SendToken, got nil")
	}

	// Repository must NOT have a record with BROADCAST status
	record, findErr := mockRepo.FindByID(context.Background(), wID)
	if findErr == nil && record.Status == contracts.WithdrawalStatusBroadcast {
		t.Fatalf("CRITICAL FLAW: Repository contains BROADCAST record after SendToken failed!")
	}

	// 2. Recovery: RPC comes back online
	failingChain.failNext.Store(false)
	err = payoutSvc.ProcessWithdrawalRequest(context.Background(), req)
	if err != nil {
		t.Fatalf("expected retry to succeed after RPC recovery, got: %v", err)
	}

	record, findErr = mockRepo.FindByID(context.Background(), wID)
	if findErr != nil {
		t.Fatalf("expected to find record after successful retry, got: %v", findErr)
	}
	if record.Status != contracts.WithdrawalStatusBroadcast {
		t.Errorf("expected status BROADCAST after recovery, got: %s", record.Status)
	}
}

// TestAdversarial_ConcurrentRetryPayout_NeedsReview tests whether multiple concurrent admin retries
// on a NEEDS_REVIEW payout could cause race conditions or duplicate SendToken broadcasts.
func TestAdversarial_ConcurrentRetryPayout_NeedsReview(t *testing.T) {
	mockChain := blockchain.NewMockChainClient(nil)
	mockChain.SetRejectConcurrent(true)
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

	ctx := context.Background()
	withdrawalID := uuid.New()
	reason := "unconfirmed transaction timeout"

	_ = mockRepo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  withdrawalID,
		ToAddress:     "0x7777777777777777777777777777777777777777",
		ReceiveAmount: decimal.NewFromFloat(50.0),
		TxHash:        "0xoldhash",
		Status:        contracts.WithdrawalStatusNeedsReview,
		FailureReason: &reason,
	})

	const concurrency = 10
	startBarrier := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, concurrency)

	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startBarrier

			if err := payoutSvc.RetryPayout(context.Background(), withdrawalID); err != nil {
				errCh <- err
			}
		}()
	}

	close(startBarrier)
	wg.Wait()
	close(errCh)

	sendCalls := mockChain.GetSendCalls()
	t.Logf("SendToken calls during concurrent RetryPayout: %d", sendCalls)
	for err := range errCh {
		t.Logf("Error from RetryPayout: %v", err)
	}

	if sendCalls != 1 {
		t.Errorf("CONCURRENCY / DOUBLE-PAYOUT VULNERABILITY: SendToken was invoked %d times during concurrent RetryPayout! Expected exactly 1.", sendCalls)
	}
}


