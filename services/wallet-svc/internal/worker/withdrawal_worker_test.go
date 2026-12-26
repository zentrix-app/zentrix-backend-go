package worker_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/worker"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// mockWalletService records calls made from the subscriber goroutine.
type mockWalletService struct {
	service.WalletService // methods the worker never calls

	mu              sync.Mutex
	confirmedID     uuid.UUID
	confirmedBlock  int64
	confirmedTxHash string
	failedID        uuid.UUID
	failedReason    string
	reviewID        uuid.UUID
	reviewReason    string
	broadcastID     uuid.UUID
	broadcastTxHash string
	settleErr       error
}

func (m *mockWalletService) snapshot() mockWalletService {
	m.mu.Lock()
	defer m.mu.Unlock()
	return mockWalletService{
		confirmedID: m.confirmedID, confirmedBlock: m.confirmedBlock, confirmedTxHash: m.confirmedTxHash,
		failedID: m.failedID, failedReason: m.failedReason, reviewID: m.reviewID, reviewReason: m.reviewReason,
		broadcastID: m.broadcastID, broadcastTxHash: m.broadcastTxHash,
	}
}

func (m *mockWalletService) GetWallet(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.WalletAccount, error) {
	return nil, nil
}

func (m *mockWalletService) ListWithdrawals(ctx context.Context, tenantID, tenantUserID uuid.UUID, limit, offset int) ([]entity.Withdrawal, int64, error) {
	return nil, 0, nil
}

func (m *mockWalletService) RequestWithdrawal(ctx context.Context, cmd service.RequestWithdrawalCommand) (*entity.Withdrawal, error) {
	return nil, nil
}

func (m *mockWalletService) ConfirmWithdrawal(ctx context.Context, withdrawalID uuid.UUID, blockNumber int64, txHash string) (*entity.Withdrawal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.confirmedID = withdrawalID
	m.confirmedBlock = blockNumber
	m.confirmedTxHash = txHash
	if m.settleErr != nil {
		return nil, m.settleErr
	}
	return &entity.Withdrawal{ID: withdrawalID, Status: entity.WithdrawalStatusConfirmed}, nil
}

func (m *mockWalletService) FailWithdrawal(ctx context.Context, withdrawalID uuid.UUID, reason string) (*entity.Withdrawal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failedID = withdrawalID
	m.failedReason = reason
	return &entity.Withdrawal{ID: withdrawalID, Status: entity.WithdrawalStatusFailed}, nil
}

func (m *mockWalletService) AdminConfirmWithdrawal(context.Context, uuid.UUID, int64, string, uuid.UUID, bool) (*entity.Withdrawal, error) {
	return nil, nil
}

func (m *mockWalletService) AdminFailWithdrawal(context.Context, uuid.UUID, string, uuid.UUID, bool) (*entity.Withdrawal, error) {
	return nil, nil
}

func (m *mockWalletService) MarkWithdrawalNeedsReview(ctx context.Context, withdrawalID uuid.UUID, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reviewID = withdrawalID
	m.reviewReason = reason
	return nil
}

func (m *mockWalletService) BroadcastWithdrawal(ctx context.Context, withdrawalID uuid.UUID, txHash *string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.broadcastID = withdrawalID
	if txHash != nil {
		m.broadcastTxHash = *txHash
	}
	return nil
}

func TestWithdrawalStatusWorker_ConfirmedAndFailed(t *testing.T) {
	memBus := messaging.NewMemoryBus()
	mockSvc := &mockWalletService{}
	statusWorker := worker.NewWithdrawalStatusWorker(memBus, mockSvc, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := statusWorker.Start(ctx); err != nil {
		t.Fatalf("failed to start status worker: %v", err)
	}

	wID := uuid.New()
	txHash := "0x9c1fe2a4b8893e"
	blockNum := int64(45000100)

	confPayload, _ := json.Marshal(worker.WithdrawalStatusUpdateEvent{
		WithdrawalID: wID,
		Status:       entity.WithdrawalStatusConfirmed,
		TxHash:       &txHash,
		BlockNumber:  &blockNum,
		UpdatedAt:    time.Now().UTC(),
	})

	if err := memBus.Publish(ctx, worker.WithdrawalStatusTopic, wID.String(), confPayload); err != nil {
		t.Fatalf("failed to publish confirmed status: %v", err)
	}

	time.Sleep(50 * time.Millisecond)

	got := mockSvc.snapshot()
	if got.confirmedID != wID {
		t.Errorf("expected confirmed ID %s, got %s", wID, got.confirmedID)
	}
	if got.confirmedBlock != blockNum {
		t.Errorf("expected block %d, got %d", blockNum, got.confirmedBlock)
	}
	if got.confirmedTxHash != txHash {
		t.Errorf("expected txHash %s, got %s", txHash, got.confirmedTxHash)
	}

	failedWID := uuid.New()
	reason := "reverted on-chain"
	failPayload, _ := json.Marshal(worker.WithdrawalStatusUpdateEvent{
		WithdrawalID:  failedWID,
		Status:        entity.WithdrawalStatusFailed,
		FailureReason: &reason,
		UpdatedAt:     time.Now().UTC(),
	})

	if err := memBus.Publish(ctx, worker.WithdrawalStatusTopic, failedWID.String(), failPayload); err != nil {
		t.Fatalf("failed to publish fail status: %v", err)
	}

	time.Sleep(50 * time.Millisecond)

	got = mockSvc.snapshot()
	if got.failedID != failedWID {
		t.Errorf("expected failed ID %s, got %s", failedWID, got.failedID)
	}
	if got.failedReason != reason {
		t.Errorf("expected failed reason %s, got %s", reason, got.failedReason)
	}

	reviewWID := uuid.New()
	reviewReason := "no receipt after 2h"
	reviewPayload, _ := json.Marshal(worker.WithdrawalStatusUpdateEvent{
		WithdrawalID:  reviewWID,
		Status:        entity.WithdrawalStatusNeedsReview,
		FailureReason: &reviewReason,
		UpdatedAt:     time.Now().UTC(),
	})
	if err := memBus.Publish(ctx, worker.WithdrawalStatusTopic, reviewWID.String(), reviewPayload); err != nil {
		t.Fatalf("failed to publish review status: %v", err)
	}

	time.Sleep(50 * time.Millisecond)

	got = mockSvc.snapshot()
	if got.reviewID != reviewWID || got.reviewReason != reviewReason {
		t.Errorf("expected review %s (%s), got %s (%s)", reviewWID, reviewReason, got.reviewID, got.reviewReason)
	}

	broadcastTxHash := "0xbroadcast123"
	bcastPayload, _ := json.Marshal(worker.WithdrawalStatusUpdateEvent{
		WithdrawalID: wID,
		Status:       entity.WithdrawalStatusBroadcast,
		TxHash:       &broadcastTxHash,
		UpdatedAt:    time.Now().UTC(),
	})
	if err := memBus.Publish(ctx, worker.WithdrawalStatusTopic, wID.String(), bcastPayload); err != nil {
		t.Fatalf("failed to publish broadcast status: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	got = mockSvc.snapshot()
	if got.broadcastID != wID {
		t.Errorf("expected broadcast ID %s, got %s", wID, got.broadcastID)
	}
	if got.broadcastTxHash != broadcastTxHash {
		t.Errorf("expected broadcast tx hash %s, got %s", broadcastTxHash, got.broadcastTxHash)
	}
}

type captureSub struct{ handler messaging.Handler }

func (c *captureSub) Subscribe(_ context.Context, _, _ string, h messaging.Handler) error {
	c.handler = h
	return nil
}
func (c *captureSub) Close() error { return nil }

func TestWithdrawalStatusWorker_FinalStateConflictIsCommitted(t *testing.T) {
	for name, tc := range map[string]struct {
		err       error
		wantRetry bool
	}{
		"already final": {fmt.Errorf("%w: cannot confirm withdrawal in FAILED state", service.ErrWithdrawalNotSettleable), false},
		"unknown":       {repository.ErrWithdrawalNotFound, false},
		"db down":       {errors.New("connection refused"), true},
	} {
		sub := &captureSub{}
		svc := &mockWalletService{settleErr: tc.err}
		if err := worker.NewWithdrawalStatusWorker(sub, svc, nil).Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		payload, _ := json.Marshal(worker.WithdrawalStatusUpdateEvent{WithdrawalID: uuid.New(), Status: entity.WithdrawalStatusConfirmed})
		err := sub.handler(context.Background(), "k", payload)
		if (err != nil) != tc.wantRetry {
			t.Fatalf("%s: handler err = %v, want retry=%v", name, err, tc.wantRetry)
		}
	}
}

func TestWithdrawalStatusWorker_StartAndStop(t *testing.T) {
	bus := messaging.NewMemoryBus()
	svc := &mockWalletService{}
	w := worker.NewWithdrawalStatusWorker(bus, svc, nil)

	w.Stop()

	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	w.Stop()
}

func TestWithdrawalStatusWorker_LogsWithTheRequestOfTheMessage(t *testing.T) {
	core, logs := observer.New(zap.InfoLevel)
	bus := messaging.NewMemoryBus().WithOptions(messaging.WithSyncDispatch(true))
	svc := &mockWalletService{settleErr: errors.New("db down")}
	w := worker.NewWithdrawalStatusWorker(bus, svc, logger.NewZapLogger(zap.New(core)))
	if err := w.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()
	payload, err := json.Marshal(worker.WithdrawalStatusUpdateEvent{WithdrawalID: uuid.New(), Status: entity.WithdrawalStatusConfirmed})
	if err != nil {
		t.Fatal(err)
	}
	_ = bus.Publish(logger.ContextWithRequestID(context.Background(), "req-1"), worker.WithdrawalStatusTopic, "k", payload)
	if logs.Len() != 2 {
		t.Fatalf("%d log lines, want the update and its failure", logs.Len())
	}
	for _, l := range logs.All() {
		if l.ContextMap()["request_id"] != "req-1" {
			t.Errorf("%q has no request ID", l.Message)
		}
	}
}
