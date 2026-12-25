package worker_test

import (
	"context"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/worker"
)

type mockConfirmationPayoutService struct {
	checkCalls        atomic.Int64
	trackedCountCalls atomic.Int64
	onCheck           func(ctx context.Context)
}

func (m *mockConfirmationPayoutService) ProcessWithdrawalRequest(ctx context.Context, req *entity.WithdrawalRequestEvent) error {
	return nil
}

func (m *mockConfirmationPayoutService) CheckPendingConfirmations(ctx context.Context) {
	m.checkCalls.Add(1)
	if m.onCheck != nil {
		m.onCheck(ctx)
	}
}

func (m *mockConfirmationPayoutService) GetPayoutStatus(ctx context.Context, withdrawalID uuid.UUID) (*entity.TrackedPayout, error) {
	return nil, nil
}

func (m *mockConfirmationPayoutService) GetHotWalletBalance(ctx context.Context) (map[string]interface{}, error) {
	return nil, nil
}

func (m *mockConfirmationPayoutService) CheckPayment(context.Context, uuid.UUID, string) (contracts.ChainCheck, error) {
	return contracts.ChainCheck{}, nil
}

func (m *mockConfirmationPayoutService) CheckRefund(context.Context, uuid.UUID) (contracts.ChainCheck, error) {
	return contracts.ChainCheck{}, nil
}

func (m *mockConfirmationPayoutService) CountActive(ctx context.Context) (int, error) {
	m.trackedCountCalls.Add(1)
	return 0, nil
}

func newTestLogger() logger.Logger {
	return logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{Level: "info", Stdout: false}))
}

func TestConfirmationWorker_PollsDirectlyWithoutGetTrackedCount(t *testing.T) {
	svc := &mockConfirmationPayoutService{}
	log := newTestLogger()

	w := worker.NewConfirmationWorker(svc, 10*time.Millisecond, log)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w.Start(ctx)
	time.Sleep(50 * time.Millisecond)
	w.Stop()

	checkCount := svc.checkCalls.Load()
	if checkCount == 0 {
		t.Fatalf("expected CheckPendingConfirmations to be called at least once, got 0")
	}

	trackedCalls := svc.trackedCountCalls.Load()
	if trackedCalls != 0 {
		t.Fatalf("expected GetTrackedCount to be called 0 times, got %d", trackedCalls)
	}
}

func TestConfirmationWorker_GracefulShutdown_Stop(t *testing.T) {
	svc := &mockConfirmationPayoutService{}
	log := newTestLogger()

	w := worker.NewConfirmationWorker(svc, 10*time.Millisecond, log)
	ctx := context.Background()

	w.Start(ctx)
	time.Sleep(25 * time.Millisecond)

	done := make(chan struct{})
	go func() {
		w.Stop()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("worker.Stop() timed out")
	}
}

func TestConfirmationWorker_Stop_Idempotent(t *testing.T) {
	svc := &mockConfirmationPayoutService{}
	log := newTestLogger()

	w := worker.NewConfirmationWorker(svc, 10*time.Millisecond, log)
	ctx := context.Background()

	w.Start(ctx)
	time.Sleep(15 * time.Millisecond)

	w.Stop()
	w.Stop()
	w.Stop()
}

func TestConfirmationWorker_ContextCancellation(t *testing.T) {
	svc := &mockConfirmationPayoutService{}
	log := newTestLogger()

	w := worker.NewConfirmationWorker(svc, 10*time.Millisecond, log)
	ctx, cancel := context.WithCancel(context.Background())

	w.Start(ctx)
	time.Sleep(15 * time.Millisecond)
	cancel()

	time.Sleep(30 * time.Millisecond)

	callsBefore := svc.checkCalls.Load()
	time.Sleep(30 * time.Millisecond)
	callsAfter := svc.checkCalls.Load()

	if callsAfter > callsBefore+1 {
		t.Fatalf("worker continued running after context cancellation: %d -> %d", callsBefore, callsAfter)
	}
}

func TestConfirmationWorker_InFlightWait(t *testing.T) {
	inFlight := atomic.Bool{}
	completed := atomic.Bool{}

	svc := &mockConfirmationPayoutService{
		onCheck: func(ctx context.Context) {
			inFlight.Store(true)
			select {
			case <-time.After(50 * time.Millisecond):
				completed.Store(true)
			case <-ctx.Done():
			}
			inFlight.Store(false)
		},
	}
	log := newTestLogger()

	w := worker.NewConfirmationWorker(svc, 5*time.Millisecond, log)
	w.Start(context.Background())

	for i := 0; i < 50; i++ {
		if inFlight.Load() {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}

	stopStart := time.Now()
	w.Stop()
	stopDuration := time.Since(stopStart)

	if !completed.Load() && stopDuration < 30*time.Millisecond {
		t.Fatalf("Stop() did not wait for in-flight CheckPendingConfirmations to complete, duration: %v", stopDuration)
	}
}

func (m *mockConfirmationPayoutService) ProcessQueue(context.Context) {}

func (m *mockConfirmationPayoutService) ScreenAddress(context.Context, string) (bool, error) {
	return false, nil
}

func (m *mockConfirmationPayoutService) VaultAvailable(context.Context) (decimal.Decimal, error) {
	return decimal.Zero, nil
}

func (m *mockConfirmationPayoutService) Ledger(context.Context, time.Time) (entity.PayoutLedger, error) {
	return entity.PayoutLedger{}, nil
}

type blockingQueue struct {
	mockConfirmationPayoutService
	started chan struct{}
}

func (b *blockingQueue) ProcessQueue(ctx context.Context) {
	close(b.started)
	<-ctx.Done()
}

func TestQueueWorker_StopEndsARunningCycle(t *testing.T) {
	svc := &blockingQueue{started: make(chan struct{})}
	w := worker.NewQueueWorker(svc, time.Millisecond, newTestLogger())
	w.Start(context.Background())
	<-svc.started
	stopped := make(chan struct{})
	go func() { w.Stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop waits for a queue that never ends")
	}
}
