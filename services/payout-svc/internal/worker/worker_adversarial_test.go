package worker_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/worker"
)

// threadSafeAdversarialService provides concurrent-safe mock capabilities for stress testing.
type threadSafeAdversarialService struct {
	checkCalls        atomic.Int64
	trackedCountCalls atomic.Int64
	processCalls      atomic.Int64

	mu        sync.RWMutex
	onCheck   func(ctx context.Context)
	onProcess func(ctx context.Context, req *entity.WithdrawalRequestEvent) error
}

func (s *threadSafeAdversarialService) ProcessWithdrawalRequest(ctx context.Context, req *entity.WithdrawalRequestEvent) error {
	s.processCalls.Add(1)
	s.mu.RLock()
	fn := s.onProcess
	s.mu.RUnlock()

	if fn != nil {
		return fn(ctx, req)
	}
	return nil
}

func (s *threadSafeAdversarialService) CheckPendingConfirmations(ctx context.Context) {
	s.checkCalls.Add(1)
	s.mu.RLock()
	fn := s.onCheck
	s.mu.RUnlock()

	if fn != nil {
		fn(ctx)
	}
}

func (s *threadSafeAdversarialService) GetPayoutStatus(ctx context.Context, withdrawalID uuid.UUID) (*entity.TrackedPayout, error) {
	return nil, nil
}

func (s *threadSafeAdversarialService) RetryPayout(ctx context.Context, withdrawalID uuid.UUID) error {
	return nil
}

func (s *threadSafeAdversarialService) GetHotWalletBalance(ctx context.Context) (map[string]interface{}, error) {
	return nil, nil
}

func (s *threadSafeAdversarialService) GetTrackedCount() int {
	s.trackedCountCalls.Add(1)
	return 0
}

// ---------------------------------------------------------------------------
// 1. CONFIRMATION WORKER ADVERSARIAL STRESS TESTS
// ---------------------------------------------------------------------------

// TestAdversarial_ConfirmationWorker_ConcurrentStop verifies that 100 goroutines
// concurrently calling Stop() do not cause panics (sync.Once validation) or deadlocks.
func TestAdversarial_ConfirmationWorker_ConcurrentStop(t *testing.T) {
	svc := &threadSafeAdversarialService{}
	log := newTestLogger()
	w := worker.NewConfirmationWorker(svc, 5*time.Millisecond, log)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w.Start(ctx)
	time.Sleep(20 * time.Millisecond)

	const goroutines = 100
	var wg sync.WaitGroup
	wg.Add(goroutines)

	startBarrier := make(chan struct{})

	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			<-startBarrier
			w.Stop()
		}()
	}

	// Release all callers simultaneously
	close(startBarrier)

	stopDone := make(chan struct{})
	go func() {
		wg.Wait()
		close(stopDone)
	}()

	select {
	case <-stopDone:
		// Succeeded without deadlock or panic
	case <-time.After(3 * time.Second):
		t.Fatal("deadlock detected: concurrent Stop() did not complete within 3s")
	}

	// Sequential Stop() calls must continue to be idempotent
	for i := 0; i < 20; i++ {
		w.Stop()
	}
}

// TestAdversarial_ConfirmationWorker_StopWithoutStart verifies that calling Stop()
// on an unstarted worker safely returns immediately without panic or hang.
func TestAdversarial_ConfirmationWorker_StopWithoutStart(t *testing.T) {
	svc := &threadSafeAdversarialService{}
	log := newTestLogger()
	w := worker.NewConfirmationWorker(svc, 5*time.Millisecond, log)

	const goroutines = 50
	var wg sync.WaitGroup
	wg.Add(goroutines)

	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			w.Stop()
		}()
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		// Safe
	case <-time.After(2 * time.Second):
		t.Fatal("Stop() without Start() hung or deadlocked")
	}
}

// TestAdversarial_ConfirmationWorker_InFlightLongOperation_Blocking verifies that
// when CheckPendingConfirmations is actively executing, Stop() strictly blocks until
// the operation completes (wg.Wait() validation).
func TestAdversarial_ConfirmationWorker_InFlightLongOperation_Blocking(t *testing.T) {
	opStarted := make(chan struct{})
	opCanFinish := make(chan struct{})
	opFinished := atomic.Bool{}

	svc := &threadSafeAdversarialService{
		onCheck: func(ctx context.Context) {
			select {
			case <-opStarted:
				// Already signaled once
			default:
				close(opStarted)
			}
			<-opCanFinish
			time.Sleep(50 * time.Millisecond)
			opFinished.Store(true)
		},
	}

	log := newTestLogger()
	w := worker.NewConfirmationWorker(svc, 5*time.Millisecond, log)
	w.Start(context.Background())

	// Wait until CheckPendingConfirmations is actively in-flight
	select {
	case <-opStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not start CheckPendingConfirmations in time")
	}

	stopCompleted := atomic.Bool{}
	stopDone := make(chan struct{})

	go func() {
		w.Stop()
		stopCompleted.Store(true)
		close(stopDone)
	}()

	// Verify Stop() is blocked while operation is still in-flight
	time.Sleep(30 * time.Millisecond)
	if stopCompleted.Load() {
		t.Fatal("Stop() returned prematurely while CheckPendingConfirmations was still running")
	}

	// Release operation
	close(opCanFinish)

	// Now Stop() must finish
	select {
	case <-stopDone:
		if !opFinished.Load() {
			t.Fatal("Stop() returned before CheckPendingConfirmations was marked finished")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Stop() hung after in-flight operation finished")
	}
}

// TestAdversarial_ConfirmationWorker_ZeroCallsToGetTrackedCount_HighFrequency verifies
// that even under intense polling (2ms ticker for 100ms), zero calls to GetTrackedCount occur.
func TestAdversarial_ConfirmationWorker_ZeroCallsToGetTrackedCount_HighFrequency(t *testing.T) {
	svc := &threadSafeAdversarialService{}
	log := newTestLogger()
	w := worker.NewConfirmationWorker(svc, 2*time.Millisecond, log)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w.Start(ctx)
	time.Sleep(100 * time.Millisecond)
	w.Stop()

	checks := svc.checkCalls.Load()
	tracked := svc.trackedCountCalls.Load()

	if checks < 15 {
		t.Fatalf("expected at least 15 checks under 2ms ticker, got %d", checks)
	}
	if tracked != 0 {
		t.Fatalf("VIOLATION: GetTrackedCount was called %d times during polling (must be 0)", tracked)
	}
}

// TestAdversarial_ConfirmationWorker_ContextCancellationVsStop verifies that canceling
// the context exits the worker loop cleanly, and calling Stop() afterwards remains safe.
func TestAdversarial_ConfirmationWorker_ContextCancellationVsStop(t *testing.T) {
	svc := &threadSafeAdversarialService{}
	log := newTestLogger()
	w := worker.NewConfirmationWorker(svc, 5*time.Millisecond, log)

	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx)
	time.Sleep(15 * time.Millisecond)

	// Cancel context first
	cancel()
	time.Sleep(25 * time.Millisecond)

	// Now call Stop()
	done := make(chan struct{})
	go func() {
		w.Stop()
		close(done)
	}()

	select {
	case <-done:
		// Succeeded cleanly
	case <-time.After(1 * time.Second):
		t.Fatal("Stop() after context cancellation hung")
	}
}

// ---------------------------------------------------------------------------
// 2. KAFKA CONSUMER & POISON PILL ADVERSARIAL STRESS TESTS
// ---------------------------------------------------------------------------

// TestAdversarial_PayoutWorker_SyntacticPoisonPills tests that 14 different malformed/syntactically
// invalid payloads are safely dropped (returning nil to commit Kafka offset) without calling the service.
func TestAdversarial_PayoutWorker_SyntacticPoisonPills(t *testing.T) {
	sub := &mockSubscriber{}
	log := newTestLogger()
	svc := &threadSafeAdversarialService{}
	w := worker.NewPayoutWorker(sub, svc, "withdrawals-requested", "payout-group", log)

	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("failed to start worker: %v", err)
	}

	malformedInputs := []struct {
		desc    string
		payload []byte
	}{
		{"Empty byte slice", []byte{}},
		{"Whitespace only", []byte("    \n\t  ")},
		{"Truncated JSON object open", []byte("{\"withdrawal_id\":")},
		{"Invalid JSON syntax", []byte("{\"withdrawal_id\": 12345, missing_colon}")},
		{"Non-UUID string for withdrawal_id", []byte("{\"withdrawal_id\": \"not-a-valid-uuid\"}")},
		{"Invalid number for receive_amount", []byte("{\"receive_amount\": \"not_a_decimal\"}")},
		{"Raw binary non-UTF8 garbage", []byte{0x00, 0xFF, 0xDE, 0xAD, 0xBE, 0xEF, 0x01, 0x02}},
		{"JSON null primitive", []byte("null")},
		{"JSON number primitive", []byte("987654321")},
		{"JSON string primitive", []byte("\"plain string payload\"")},
		{"JSON boolean primitive", []byte("true")},
		{"JSON array primitive", []byte("[1, 2, 3]")},
		{"JSON array of objects", []byte("[{\"withdrawal_id\":\"00000000-0000-0000-0000-000000000000\"}]")},
		{"Type mismatch: integer for tenant_id", []byte("{\"tenant_id\": 42}")},
	}

	for _, tc := range malformedInputs {
		t.Run(tc.desc, func(t *testing.T) {
			svc.processCalls.Store(0)

			err := sub.handler(context.Background(), "poison-key", tc.payload)
			if err != nil {
				t.Fatalf("syntactic poison pill MUST return nil to drop and commit offset, got error: %v", err)
			}

			if calls := svc.processCalls.Load(); calls != 0 {
				t.Fatalf("payout service MUST NOT be invoked for malformed payload, got %d calls", calls)
			}
		})
	}
}

// TestAdversarial_PayoutWorker_SemanticPoisonPills tests that all semantically invalid
// payloads (nil UUIDs, missing address, zero/negative amount) are dropped and return nil.
func TestAdversarial_PayoutWorker_SemanticPoisonPills(t *testing.T) {
	sub := &mockSubscriber{}
	log := newTestLogger()
	svc := &threadSafeAdversarialService{}
	w := worker.NewPayoutWorker(sub, svc, "withdrawals-requested", "payout-group", log)

	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("failed to start worker: %v", err)
	}

	validUUID := uuid.New()
	validTenant := uuid.New()
	validAddr := "0x742d35Cc6634C0532925a3b844Bc454e4438f44e"

	semanticCases := []struct {
		desc  string
		event entity.WithdrawalRequestEvent
	}{
		{
			desc: "Nil WithdrawalID",
			event: entity.WithdrawalRequestEvent{
				WithdrawalID:  uuid.Nil,
				TenantID:      validTenant,
				ToAddress:     validAddr,
				ReceiveAmount: decimal.NewFromFloat(100.0),
			},
		},
		{
			desc: "Nil TenantID",
			event: entity.WithdrawalRequestEvent{
				WithdrawalID:  validUUID,
				TenantID:      uuid.Nil,
				ToAddress:     validAddr,
				ReceiveAmount: decimal.NewFromFloat(100.0),
			},
		},
		{
			desc: "Empty ToAddress",
			event: entity.WithdrawalRequestEvent{
				WithdrawalID:  validUUID,
				TenantID:      validTenant,
				ToAddress:     "",
				ReceiveAmount: decimal.NewFromFloat(100.0),
			},
		},
		{
			desc: "Exact Zero ReceiveAmount",
			event: entity.WithdrawalRequestEvent{
				WithdrawalID:  validUUID,
				TenantID:      validTenant,
				ToAddress:     validAddr,
				ReceiveAmount: decimal.Zero,
			},
		},
		{
			desc: "Negative ReceiveAmount (-10.5)",
			event: entity.WithdrawalRequestEvent{
				WithdrawalID:  validUUID,
				TenantID:      validTenant,
				ToAddress:     validAddr,
				ReceiveAmount: decimal.NewFromFloat(-10.5),
			},
		},
		{
			desc: "Extremely small negative ReceiveAmount (-0.000000000000000001)",
			event: entity.WithdrawalRequestEvent{
				WithdrawalID:  validUUID,
				TenantID:      validTenant,
				ToAddress:     validAddr,
				ReceiveAmount: decimal.RequireFromString("-0.000000000000000001"),
			},
		},
		{
			desc: "Both WithdrawalID and TenantID are Nil",
			event: entity.WithdrawalRequestEvent{
				WithdrawalID:  uuid.Nil,
				TenantID:      uuid.Nil,
				ToAddress:     validAddr,
				ReceiveAmount: decimal.NewFromFloat(10.0),
			},
		},
		{
			desc: "All fields zero/nil",
			event: entity.WithdrawalRequestEvent{
				WithdrawalID:  uuid.Nil,
				TenantID:      uuid.Nil,
				ToAddress:     "",
				ReceiveAmount: decimal.Zero,
			},
		},
	}

	for _, tc := range semanticCases {
		t.Run(tc.desc, func(t *testing.T) {
			svc.processCalls.Store(0)

			payload, err := json.Marshal(tc.event)
			if err != nil {
				t.Fatalf("failed to marshal event: %v", err)
			}

			handlerErr := sub.handler(context.Background(), tc.event.WithdrawalID.String(), payload)
			if handlerErr != nil {
				t.Fatalf("semantic poison pill MUST return nil to drop without retrying, got: %v", handlerErr)
			}

			if calls := svc.processCalls.Load(); calls != 0 {
				t.Fatalf("payout service MUST NOT be called for semantic poison pill, got %d calls", calls)
			}
		})
	}
}

// TestAdversarial_PayoutWorker_TransientErrorsTriggerRetry verifies that transient
// failures from payoutSvc propagate the error back to Kafka to trigger retries.
func TestAdversarial_PayoutWorker_TransientErrorsTriggerRetry(t *testing.T) {
	sub := &mockSubscriber{}
	log := newTestLogger()

	transientErrors := []error{
		errors.New("database connection pool exhausted"),
		errors.New("evm rpc gateway timeout (504 Gateway Timeout)"),
		errors.New("nonce lock acquisition timed out"),
		context.DeadlineExceeded,
	}

	for _, expectedErr := range transientErrors {
		t.Run(expectedErr.Error(), func(t *testing.T) {
			svc := &threadSafeAdversarialService{
				onProcess: func(ctx context.Context, req *entity.WithdrawalRequestEvent) error {
					return expectedErr
				},
			}
			w := worker.NewPayoutWorker(sub, svc, "withdrawals-requested", "payout-group", log)
			_ = w.Start(context.Background())

			event := entity.WithdrawalRequestEvent{
				WithdrawalID:  uuid.New(),
				TenantID:      uuid.New(),
				ToAddress:     "0x742d35Cc6634C0532925a3b844Bc454e4438f44e",
				ReceiveAmount: decimal.NewFromFloat(50.0),
			}
			payload, _ := json.Marshal(event)

			err := sub.handler(context.Background(), event.WithdrawalID.String(), payload)
			if err == nil {
				t.Fatal("transient error MUST propagate back to Kafka to trigger retry, got nil")
			}
			if !errors.Is(err, expectedErr) && err.Error() != expectedErr.Error() {
				t.Fatalf("expected error %v, got %v", expectedErr, err)
			}
		})
	}
}

// TestAdversarial_PayoutWorker_HighConcurrencyMassiveThroughput tests 200 concurrent
// Kafka messages containing a mixture of valid, syntactic poison, semantic poison,
// and transient error payloads to verify zero deadlocks, race conditions, or state corruptions.
func TestAdversarial_PayoutWorker_HighConcurrencyMassiveThroughput(t *testing.T) {
	sub := &mockSubscriber{}
	log := newTestLogger()

	var processedCount atomic.Int64
	var transientErrCount atomic.Int64

	transientSentinel := errors.New("simulated transient database blip")

	svc := &threadSafeAdversarialService{
		onProcess: func(ctx context.Context, req *entity.WithdrawalRequestEvent) error {
			// If recipient email contains "transient-fail", simulate retryable error
			if req.RecipientEmail == "transient-fail@example.com" {
				transientErrCount.Add(1)
				return transientSentinel
			}
			processedCount.Add(1)
			return nil
		},
	}

	w := worker.NewPayoutWorker(sub, svc, "withdrawals-requested", "payout-group", log)
	_ = w.Start(context.Background())

	const (
		numValid     = 50
		numSyntax    = 50
		numSemantic  = 50
		numTransient = 50
		totalMsgs    = numValid + numSyntax + numSemantic + numTransient
	)

	type testMsg struct {
		key         string
		payload     []byte
		expectError bool
	}

	messages := make([]testMsg, 0, totalMsgs)

	// 1. Valid messages
	for i := 0; i < numValid; i++ {
		ev := entity.WithdrawalRequestEvent{
			WithdrawalID:  uuid.New(),
			TenantID:      uuid.New(),
			ToAddress:     fmt.Sprintf("0x%040x", i+1),
			ReceiveAmount: decimal.NewFromInt(int64(i + 1)),
		}
		data, _ := json.Marshal(ev)
		messages = append(messages, testMsg{key: ev.WithdrawalID.String(), payload: data, expectError: false})
	}

	// 2. Syntactic poison pills
	for i := 0; i < numSyntax; i++ {
		messages = append(messages, testMsg{
			key:         fmt.Sprintf("syntax-%d", i),
			payload:     []byte(fmt.Sprintf("{invalid-json-content-%d", i)),
			expectError: false,
		})
	}

	// 3. Semantic poison pills
	for i := 0; i < numSemantic; i++ {
		ev := entity.WithdrawalRequestEvent{
			WithdrawalID:  uuid.Nil, // Poison!
			TenantID:      uuid.New(),
			ToAddress:     "0x12345",
			ReceiveAmount: decimal.Zero, // Poison!
		}
		data, _ := json.Marshal(ev)
		messages = append(messages, testMsg{key: "semantic-nil", payload: data, expectError: false})
	}

	// 4. Transient error messages
	for i := 0; i < numTransient; i++ {
		ev := entity.WithdrawalRequestEvent{
			WithdrawalID:   uuid.New(),
			TenantID:       uuid.New(),
			RecipientEmail: "transient-fail@example.com",
			ToAddress:      fmt.Sprintf("0x%040x", i+1000),
			ReceiveAmount:  decimal.NewFromInt(10),
		}
		data, _ := json.Marshal(ev)
		messages = append(messages, testMsg{key: ev.WithdrawalID.String(), payload: data, expectError: true})
	}

	// Execute all 200 messages concurrently
	var wg sync.WaitGroup
	wg.Add(totalMsgs)

	startGate := make(chan struct{})
	var (
		returnedErrors atomic.Int64
		returnedNils   atomic.Int64
	)

	for _, msg := range messages {
		m := msg
		go func() {
			defer wg.Done()
			<-startGate

			err := sub.handler(context.Background(), m.key, m.payload)
			if err != nil {
				returnedErrors.Add(1)
				if !m.expectError {
					t.Errorf("unexpected error for key %s: %v", m.key, err)
				}
			} else {
				returnedNils.Add(1)
				if m.expectError {
					t.Errorf("expected error for key %s but got nil", m.key)
				}
			}
		}()
	}

	testStart := time.Now()
	close(startGate) // Launch all 200 concurrently

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		elapsed := time.Since(testStart)
		t.Logf("200 concurrent messages processed in %v", elapsed)
	case <-time.After(5 * time.Second):
		t.Fatal("DEADLOCK: 200 concurrent Kafka messages timed out after 5s")
	}

	// Verify exact count invariants
	if processedCount.Load() != numValid {
		t.Fatalf("expected exactly %d valid requests processed, got %d", numValid, processedCount.Load())
	}
	if transientErrCount.Load() != numTransient {
		t.Fatalf("expected exactly %d transient error attempts, got %d", numTransient, transientErrCount.Load())
	}
	if returnedErrors.Load() != numTransient {
		t.Fatalf("expected exactly %d errors returned to Kafka for retry, got %d", numTransient, returnedErrors.Load())
	}
	expectedNils := int64(numValid + numSyntax + numSemantic)
	if returnedNils.Load() != expectedNils {
		t.Fatalf("expected exactly %d nils returned to Kafka (valid + dropped), got %d", expectedNils, returnedNils.Load())
	}
}

// TestAdversarial_PayoutWorker_TimeoutContextBound verifies that the context passed to
// ProcessWithdrawalRequest has a finite deadline (30s timeout configured).
func TestAdversarial_PayoutWorker_TimeoutContextBound(t *testing.T) {
	sub := &mockSubscriber{}
	log := newTestLogger()

	var deadlineFound bool
	var remaining time.Duration

	svc := &threadSafeAdversarialService{
		onProcess: func(ctx context.Context, req *entity.WithdrawalRequestEvent) error {
			dl, ok := ctx.Deadline()
			if ok {
				deadlineFound = true
				remaining = time.Until(dl)
			}
			return nil
		},
	}

	w := worker.NewPayoutWorker(sub, svc, "withdrawals-requested", "payout-group", log)
	_ = w.Start(context.Background())

	event := entity.WithdrawalRequestEvent{
		WithdrawalID:  uuid.New(),
		TenantID:      uuid.New(),
		ToAddress:     "0x742d35Cc6634C0532925a3b844Bc454e4438f44e",
		ReceiveAmount: decimal.NewFromFloat(25.0),
	}
	payload, _ := json.Marshal(event)

	err := sub.handler(context.Background(), event.WithdrawalID.String(), payload)
	if err != nil {
		t.Fatalf("unexpected handler error: %v", err)
	}

	if !deadlineFound {
		t.Fatal("ProcessWithdrawalRequest context MUST have a deadline set by worker timeout")
	}
	if remaining < 28*time.Second || remaining > 31*time.Second {
		t.Fatalf("expected timeout around 30s, got remaining: %v", remaining)
	}
}
