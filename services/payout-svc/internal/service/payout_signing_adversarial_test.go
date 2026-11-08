package service_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"go.uber.org/zap"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/blockchain"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/testutil"
)

// challengerBarrierLogger injects processing delay while MockChainClient.SendToken
// is within its active inFlight window, guaranteeing deterministic overlap across goroutines.
type challengerBarrierLogger struct {
	logger.Logger
	delay time.Duration
}

func (l *challengerBarrierLogger) Info(msg string, fields ...zap.Field) {
	if l.delay > 0 {
		time.Sleep(l.delay)
	}
	if l.Logger != nil {
		l.Logger.Info(msg, fields...)
	}
}

// challengerDelayedClient wraps MockChainClient to inject artificial processing delay
// and monitor concurrent inFlight calls to SendToken.
type challengerDelayedClient struct {
	*blockchain.MockChainClient
	delay         time.Duration
	localInFlight int32
	maxInFlight   int32
}

func newChallengerDelayedClient(delay time.Duration) *challengerDelayedClient {
	barrierLog := &challengerBarrierLogger{
		Logger: logger.NewNopLogger(),
		delay:  delay,
	}
	base := blockchain.NewMockChainClient(barrierLog)
	base.SetRejectConcurrent(true)
	return &challengerDelayedClient{
		MockChainClient: base,
		delay:           delay,
	}
}

func (d *challengerDelayedClient) SendToken(ctx context.Context, toAddress string, amount decimal.Decimal) (string, error) {
	curr := atomic.AddInt32(&d.localInFlight, 1)
	for {
		oldMax := atomic.LoadInt32(&d.maxInFlight)
		if curr <= oldMax || atomic.CompareAndSwapInt32(&d.maxInFlight, oldMax, curr) {
			break
		}
	}

	txHash, err := d.MockChainClient.SendToken(ctx, toAddress, amount)
	atomic.AddInt32(&d.localInFlight, -1)
	return txHash, err
}

func (d *challengerDelayedClient) GetMaxInFlight() int32 {
	return atomic.LoadInt32(&d.maxInFlight)
}

// challengerFailingClient allows simulating transient network or RPC failures during broadcast.
type challengerFailingClient struct {
	*blockchain.MockChainClient
	mu         sync.Mutex
	failCount  int
	callCount  int
	failReason error
}

func newChallengerFailingClient(failCount int, failReason error) *challengerFailingClient {
	base := blockchain.NewMockChainClient(nil)
	base.SetRejectConcurrent(true)
	return &challengerFailingClient{
		MockChainClient: base,
		failCount:       failCount,
		failReason:      failReason,
	}
}

func (f *challengerFailingClient) SendToken(ctx context.Context, toAddress string, amount decimal.Decimal) (string, error) {
	f.mu.Lock()
	f.callCount++
	if f.callCount <= f.failCount {
		f.mu.Unlock()
		return "", f.failReason
	}
	f.mu.Unlock()
	return f.MockChainClient.SendToken(ctx, toAddress, amount)
}

// challengerFailingRepo wraps MockPayoutRepository to inject persistence failures.
type challengerFailingRepo struct {
	*testutil.MockPayoutRepository
	mu        sync.Mutex
	failCount int
	calls     int
	err       error
}

func newChallengerFailingRepo(failCount int, err error) *challengerFailingRepo {
	return &challengerFailingRepo{
		MockPayoutRepository: testutil.NewMockPayoutRepository(),
		failCount:            failCount,
		err:                  err,
	}
}

func (r *challengerFailingRepo) Create(ctx context.Context, item *entity.TrackedPayout) error {
	r.mu.Lock()
	r.calls++
	if r.calls <= r.failCount {
		r.mu.Unlock()
		return r.err
	}
	r.mu.Unlock()
	return r.MockPayoutRepository.Create(ctx, item)
}

// =========================================================================
// ORACLE VERIFICATION / NEGATIVE CONTROL
// =========================================================================

// TestAdversarial_Oracle_NegativeControl verifies our testing oracle:
// without signingMu synchronization, direct concurrent calls to MockChainClient
// with SetRejectConcurrent(true) MUST produce nonce collision errors.
func TestAdversarial_Oracle_NegativeControl(t *testing.T) {
	// A client with simulated RPC latency (5ms) to ensure overlap across goroutines
	delayedClient := newChallengerDelayedClient(5 * time.Millisecond)

	const concurrency = 20
	var readyWg sync.WaitGroup
	readyWg.Add(concurrency)
	startGate := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, concurrency)

	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			readyWg.Done()
			<-startGate
			_, err := delayedClient.SendToken(context.Background(), "0x123", decimal.NewFromFloat(10))
			if err != nil {
				errCh <- err
			}
		}()
	}

	// Ensure all 20 goroutines are spawned and waiting before release
	readyWg.Wait()
	close(startGate)
	wg.Wait()
	close(errCh)

	var collisionErrors []error
	for err := range errCh {
		collisionErrors = append(collisionErrors, err)
	}

	if len(collisionErrors) == 0 {
		t.Fatalf("Negative control failed: expected concurrent calls without signingMu to trigger collision errors, but got 0 errors")
	}

	// Also verify that without signingMu, maxInFlight was strictly > 1
	if delayedClient.GetMaxInFlight() <= 1 {
		t.Errorf("expected maxInFlight > 1 without signingMu, got: %d", delayedClient.GetMaxInFlight())
	}

	foundExpectedMessage := false
	for _, err := range collisionErrors {
		if err != nil && err.Error() == "EVM nonce collision: concurrent transaction broadcast detected" {
			foundExpectedMessage = true
			break
		}
	}

	if !foundExpectedMessage {
		t.Errorf("expected error message 'EVM nonce collision: concurrent transaction broadcast detected', got: %v", collisionErrors[0])
	}
}

// =========================================================================
// CHALLENGE 1: 100 Concurrent Requests with Distinct IDs Under RejectConcurrent
// =========================================================================

// TestAdversarial_EVM_DistinctIDs_StrictNonceSequence verifies that signingMu
// completely serializes 100 concurrent withdrawal requests with unique IDs.
// Zero nonce collisions must occur and all nonces must be strictly monotonic (1..100).
func TestAdversarial_EVM_DistinctIDs_StrictNonceSequence(t *testing.T) {
	mockChain := blockchain.NewMockChainClient(nil)
	mockChain.SetRejectConcurrent(true)
	mockRepo := testutil.NewMockPayoutRepository()
	pub := &mockPublisher{}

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

	const numRequests = 100
	startGate := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, numRequests)

	for i := 0; i < numRequests; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startGate // Synchronized thundering start
			req := &entity.WithdrawalRequestEvent{
				WithdrawalID:   uuid.New(),
				TenantID:       uuid.New(),
				TenantUserID:   uuid.New(),
				RecipientEmail: fmt.Sprintf("user%d@example.com", idx),
				ToAddress:      fmt.Sprintf("0x%040x", idx+1),
				Amount:         decimal.NewFromFloat(50.0),
				Fee:            decimal.NewFromFloat(0.2),
				ReceiveAmount:  decimal.NewFromFloat(49.8),
				Network:        contracts.NetworkBEP20,
			}
			if err := payoutSvc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
				errCh <- err
			}
		}(i)
	}

	close(startGate)
	wg.Wait()
	close(errCh)

	// 1. Zero errors must occur
	for err := range errCh {
		t.Fatalf("unexpected error during distinct IDs concurrent processing: %v", err)
	}

	// 2. Exactly numRequests calls to SendToken
	if mockChain.GetSendCalls() != int64(numRequests) {
		t.Fatalf("expected %d send calls, got: %d", numRequests, mockChain.GetSendCalls())
	}

	// 3. Current nonce must equal numRequests
	if mockChain.GetCurrentNonce() != uint64(numRequests) {
		t.Fatalf("expected final nonce %d, got: %d", numRequests, mockChain.GetCurrentNonce())
	}

	// 4. Verify all records in repo have BROADCAST status and distinct nonces
	allPayouts := mockRepo.GetAll()
	if len(allPayouts) != numRequests {
		t.Fatalf("expected %d payouts in repository, got: %d", numRequests, len(allPayouts))
	}

	seenNonces := make(map[uint64]bool)
	for _, p := range allPayouts {
		if p.Status != contracts.WithdrawalStatusBroadcast {
			t.Errorf("payout %s has status %s, expected BROADCAST", p.WithdrawalID, p.Status)
		}
		nonce, ok := mockChain.GetTxNonce(p.TxHash)
		if !ok {
			t.Errorf("txHash %s has no assigned nonce in mockChain", p.TxHash)
		}
		if seenNonces[nonce] {
			t.Errorf("FATAL: duplicate nonce %d detected across transactions!", nonce)
		}
		seenNonces[nonce] = true
	}

	if len(seenNonces) != numRequests {
		t.Errorf("expected %d unique nonces, got: %d", numRequests, len(seenNonces))
	}
}

// =========================================================================
// CHALLENGE 2: 100 Concurrent Requests with Same ID (Duplicate Stampede)
// =========================================================================

// TestAdversarial_EVM_SameID_StampedeIdempotency verifies that when 100 goroutines
// hammer the service with the EXACT same withdrawal ID simultaneously,
// exactly ONE call reaches SendToken, zero collisions occur, and all 100 return nil.
func TestAdversarial_EVM_SameID_StampedeIdempotency(t *testing.T) {
	mockChain := blockchain.NewMockChainClient(nil)
	mockChain.SetRejectConcurrent(true)
	mockRepo := testutil.NewMockPayoutRepository()
	pub := &mockPublisher{}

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

	duplicateID := uuid.New()
	const numGoroutines = 100
	startGate := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, numGoroutines)

	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startGate
			req := &entity.WithdrawalRequestEvent{
				WithdrawalID:  duplicateID,
				ToAddress:     "0x9999999999999999999999999999999999999999",
				ReceiveAmount: decimal.NewFromFloat(100),
				Network:       contracts.NetworkBEP20,
			}
			if err := payoutSvc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
				errCh <- err
			}
		}()
	}

	close(startGate)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("unexpected error during duplicate stampede: %v", err)
	}

	// Crucial assertions: Exactly 1 SendToken, exactly 1 nonce assigned
	if mockChain.GetSendCalls() != 1 {
		t.Fatalf("FATAL: expected exactly 1 SendToken call, got: %d", mockChain.GetSendCalls())
	}
	if mockChain.GetCurrentNonce() != 1 {
		t.Fatalf("expected current nonce to be 1, got: %d", mockChain.GetCurrentNonce())
	}

	item, err := mockRepo.FindByID(context.Background(), duplicateID)
	if err != nil {
		t.Fatalf("failed to retrieve payout from repository: %v", err)
	}
	if item.Status != contracts.WithdrawalStatusBroadcast {
		t.Errorf("expected status BROADCAST, got: %s", item.Status)
	}
}

// =========================================================================
// CHALLENGE 3: Mixed High Concurrency (25 Distinct IDs x 10 Goroutines Each = 250 Total)
// =========================================================================

// TestAdversarial_EVM_MixedConcurrency_MassiveContention verifies that in
// a realistic high-traffic chaos scenario with 25 distinct withdrawal IDs, each
// receiving 10 concurrent duplicated deliveries (250 goroutines total releasing at once),
// exactly 25 SendToken calls execute with zero collisions and monotonic nonces 1..25.
func TestAdversarial_EVM_MixedConcurrency_MassiveContention(t *testing.T) {
	mockChain := blockchain.NewMockChainClient(nil)
	mockChain.SetRejectConcurrent(true)
	mockRepo := testutil.NewMockPayoutRepository()
	pub := &mockPublisher{}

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

	const distinctIDs = 25
	const duplicatesPerID = 10
	const totalGoroutines = distinctIDs * duplicatesPerID

	withdrawalIDs := make([]uuid.UUID, distinctIDs)
	for i := 0; i < distinctIDs; i++ {
		withdrawalIDs[i] = uuid.New()
	}

	startGate := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, totalGoroutines)

	for _, id := range withdrawalIDs {
		for d := 0; d < duplicatesPerID; d++ {
			wg.Add(1)
			go func(wid uuid.UUID) {
				defer wg.Done()
				<-startGate
				req := &entity.WithdrawalRequestEvent{
					WithdrawalID:  wid,
					ToAddress:     "0xMixedAddress" + wid.String()[:8],
					ReceiveAmount: decimal.NewFromFloat(75),
					Network:       contracts.NetworkBEP20,
				}
				if err := payoutSvc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
					errCh <- err
				}
			}(id)
		}
	}

	close(startGate)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("unexpected error in mixed concurrency test: %v", err)
	}

	if mockChain.GetSendCalls() != distinctIDs {
		t.Fatalf("expected exactly %d SendToken calls, got: %d", distinctIDs, mockChain.GetSendCalls())
	}
	if mockChain.GetCurrentNonce() != distinctIDs {
		t.Fatalf("expected current nonce %d, got: %d", distinctIDs, mockChain.GetCurrentNonce())
	}

	allPayouts := mockRepo.GetAll()
	if len(allPayouts) != distinctIDs {
		t.Fatalf("expected %d entries in repository, got: %d", distinctIDs, len(allPayouts))
	}
}

// =========================================================================
// CHALLENGE 4: Artificial Latency / Slow RPC Under Concurrency (inFlight Assertion)
// =========================================================================

// TestAdversarial_EVM_SlowRPC_InFlightStrictlyOne tests EVM signing under simulated
// network/RPC latency (2ms per SendToken) with 50 concurrent requests.
// We strictly assert that inFlight never exceeds 1 at any moment.
func TestAdversarial_EVM_SlowRPC_InFlightStrictlyOne(t *testing.T) {
	delayedChain := newChallengerDelayedClient(2 * time.Millisecond)
	mockRepo := testutil.NewMockPayoutRepository()
	pub := &mockPublisher{}

	payoutSvc := service.NewPayoutService(
		mockRepo,
		delayedChain,
		pub,
		"status",
		"notif",
		15,
		2*time.Hour,
		nil,
	)

	const concurrency = 50
	startGate := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, concurrency)

	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startGate
			req := &entity.WithdrawalRequestEvent{
				WithdrawalID:  uuid.New(),
				ToAddress:     fmt.Sprintf("0xDelayedAddress%d", idx),
				ReceiveAmount: decimal.NewFromFloat(20),
				Network:       contracts.NetworkBEP20,
			}
			if err := payoutSvc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
				errCh <- err
			}
		}(i)
	}

	close(startGate)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("unexpected error during slow RPC concurrency: %v", err)
	}

	// CRITICAL ASSERTION:
	// maxInFlight MUST BE 1. If signingMu was not held during SendToken,
	// with 50 concurrent goroutines and 2ms delay each, maxInFlight would spike to > 10.
	maxInFlight := delayedChain.GetMaxInFlight()
	if maxInFlight != 1 {
		t.Fatalf("CRITICAL CONCURRENCY VIOLATION: maxInFlight was %d, expected strictly 1!", maxInFlight)
	}

	if delayedChain.GetSendCalls() != concurrency {
		t.Errorf("expected %d send calls, got: %d", concurrency, delayedChain.GetSendCalls())
	}
}

// =========================================================================
// CHALLENGE 5: Error Propagation and Lock Recovery (No Deadlock)
// =========================================================================

// TestAdversarial_EVM_ErrorRecovery_NoDeadlock tests that if SendToken fails
// due to an RPC error, signingMu is properly unlocked (no leak/deadlock) and
// subsequent requests can continue without being blocked.
func TestAdversarial_EVM_ErrorRecovery_NoDeadlock(t *testing.T) {
	rpcErr := errors.New("simulated RPC node timeout 504")
	// Fails the first 2 calls, succeeds afterwards
	failingChain := newChallengerFailingClient(2, rpcErr)
	mockRepo := testutil.NewMockPayoutRepository()
	pub := &mockPublisher{}

	payoutSvc := service.NewPayoutService(
		mockRepo,
		failingChain,
		pub,
		"status",
		"notif",
		15,
		2*time.Hour,
		nil,
	)

	ctx := context.Background()

	// 1. First call fails
	req1 := &entity.WithdrawalRequestEvent{
		WithdrawalID:  uuid.New(),
		ToAddress:     "0xFail1",
		ReceiveAmount: decimal.NewFromFloat(10),
	}
	err1 := payoutSvc.ProcessWithdrawalRequest(ctx, req1)
	if !errors.Is(err1, rpcErr) {
		t.Fatalf("expected error %v, got %v", rpcErr, err1)
	}

	// 2. Second call fails
	req2 := &entity.WithdrawalRequestEvent{
		WithdrawalID:  uuid.New(),
		ToAddress:     "0xFail2",
		ReceiveAmount: decimal.NewFromFloat(15),
	}
	err2 := payoutSvc.ProcessWithdrawalRequest(ctx, req2)
	if !errors.Is(err2, rpcErr) {
		t.Fatalf("expected error %v, got %v", rpcErr, err2)
	}

	// 3. Third call MUST SUCCEED (proves signingMu was not left locked)
	req3 := &entity.WithdrawalRequestEvent{
		WithdrawalID:  uuid.New(),
		ToAddress:     "0xSuccess3",
		ReceiveAmount: decimal.NewFromFloat(20),
	}
	done := make(chan error, 1)
	go func() {
		done <- payoutSvc.ProcessWithdrawalRequest(ctx, req3)
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected success on third call, got: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("DEADLOCK DETECTED: signingMu was not unlocked after SendToken failure!")
	}

	if failingChain.GetSendCalls() != 1 {
		t.Errorf("expected 1 successful send call in failingChain, got: %d", failingChain.GetSendCalls())
	}
}

// =========================================================================
// CHALLENGE 6: Repo Failure and Lock Recovery (No Deadlock)
// =========================================================================

// TestAdversarial_EVM_RepoFailure_NoDeadlock tests that if repository.Create
// fails after SendToken, signingMu is properly unlocked and doesn't deadlock.
func TestAdversarial_EVM_RepoFailure_NoDeadlock(t *testing.T) {
	mockChain := blockchain.NewMockChainClient(nil)
	mockChain.SetRejectConcurrent(true)
	dbErr := errors.New("simulated Postgres connection reset")
	repo := newChallengerFailingRepo(1, dbErr)
	pub := &mockPublisher{}

	payoutSvc := service.NewPayoutService(
		repo,
		mockChain,
		pub,
		"status",
		"notif",
		15,
		2*time.Hour,
		nil,
	)

	ctx := context.Background()

	// 1. First call fails at repo.Create
	req1 := &entity.WithdrawalRequestEvent{
		WithdrawalID:  uuid.New(),
		ToAddress:     "0xRepoFail",
		ReceiveAmount: decimal.NewFromFloat(10),
	}
	err1 := payoutSvc.ProcessWithdrawalRequest(ctx, req1)
	if err1 == nil || !errors.Is(err1, dbErr) {
		t.Fatalf("expected error %v, got: %v", dbErr, err1)
	}

	// 2. Second call must succeed without deadlocking on signingMu
	req2 := &entity.WithdrawalRequestEvent{
		WithdrawalID:  uuid.New(),
		ToAddress:     "0xRepoSuccess",
		ReceiveAmount: decimal.NewFromFloat(20),
	}

	done := make(chan error, 1)
	go func() {
		done <- payoutSvc.ProcessWithdrawalRequest(ctx, req2)
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected success on second call, got: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("DEADLOCK DETECTED: signingMu was not unlocked after repo.Create failure!")
	}
}

// =========================================================================
// CHALLENGE 7: Concurrent Retry and New Requests
// =========================================================================

// TestAdversarial_EVM_ConcurrentRetryAndNewRequests tests that concurrent
// execution of RetryPayout (for FAILED / NEEDS_REVIEW) and new ProcessWithdrawalRequest
// calls are mutually synchronized via signingMu, producing zero collisions.
func TestAdversarial_EVM_ConcurrentRetryAndNewRequests(t *testing.T) {
	mockChain := blockchain.NewMockChainClient(nil)
	mockChain.SetRejectConcurrent(true)
	mockRepo := testutil.NewMockPayoutRepository()
	pub := &mockPublisher{}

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

	// Pre-populate 10 items in FAILED status for retry
	const numRetries = 10
	retryIDs := make([]uuid.UUID, numRetries)
	for i := 0; i < numRetries; i++ {
		id := uuid.New()
		retryIDs[i] = id
		_ = mockRepo.Create(ctx, &entity.TrackedPayout{
			WithdrawalID:  id,
			ToAddress:     fmt.Sprintf("0xRetry%d", i),
			ReceiveAmount: decimal.NewFromFloat(15),
			Status:        contracts.WithdrawalStatusFailed,
		})
	}

	// Also fire 15 new withdrawal requests concurrently
	const numNew = 15
	newIDs := make([]uuid.UUID, numNew)
	for i := 0; i < numNew; i++ {
		newIDs[i] = uuid.New()
	}

	totalOperations := numRetries + numNew
	startGate := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, totalOperations)

	// Launch retry goroutines
	for _, id := range retryIDs {
		wg.Add(1)
		go func(rid uuid.UUID) {
			defer wg.Done()
			<-startGate
			if err := payoutSvc.RetryPayout(context.Background(), rid); err != nil {
				errCh <- err
			}
		}(id)
	}

	// Launch new request goroutines
	for _, id := range newIDs {
		wg.Add(1)
		go func(nid uuid.UUID) {
			defer wg.Done()
			<-startGate
			req := &entity.WithdrawalRequestEvent{
				WithdrawalID:  nid,
				ToAddress:     "0xNewReq" + nid.String()[:8],
				ReceiveAmount: decimal.NewFromFloat(30),
				Network:       contracts.NetworkBEP20,
			}
			if err := payoutSvc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
				errCh <- err
			}
		}(id)
	}

	close(startGate)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("unexpected error during concurrent retry and new requests: %v", err)
	}

	expectedTotalCalls := int64(totalOperations)
	if mockChain.GetSendCalls() != expectedTotalCalls {
		t.Fatalf("expected %d total SendToken calls, got %d", expectedTotalCalls, mockChain.GetSendCalls())
	}
	if mockChain.GetCurrentNonce() != uint64(expectedTotalCalls) {
		t.Fatalf("expected final nonce %d, got %d", expectedTotalCalls, mockChain.GetCurrentNonce())
	}
}
