package worker_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/worker"
)

type mockWalletService struct {
	confirmedID     uuid.UUID
	confirmedBlock  int64
	confirmedTxHash string
	failedID        uuid.UUID
	failedReason    string
}

func (m *mockWalletService) GetWallet(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.WalletAccount, error) {
	return nil, nil
}

func (m *mockWalletService) RequestWithdrawal(ctx context.Context, cmd service.RequestWithdrawalCommand) (*entity.Withdrawal, error) {
	return nil, nil
}

func (m *mockWalletService) ConfirmWithdrawal(ctx context.Context, withdrawalID uuid.UUID, blockNumber int64, txHash string) (*entity.Withdrawal, error) {
	m.confirmedID = withdrawalID
	m.confirmedBlock = blockNumber
	m.confirmedTxHash = txHash
	return &entity.Withdrawal{ID: withdrawalID, Status: entity.WithdrawalStatusConfirmed}, nil
}

func (m *mockWalletService) FailWithdrawal(ctx context.Context, withdrawalID uuid.UUID, reason string) (*entity.Withdrawal, error) {
	m.failedID = withdrawalID
	m.failedReason = reason
	return &entity.Withdrawal{ID: withdrawalID, Status: entity.WithdrawalStatusFailed}, nil
}

func (m *mockWalletService) GetWithdrawal(ctx context.Context, withdrawalID uuid.UUID) (*entity.Withdrawal, error) {
	return nil, nil
}

func (m *mockWalletService) ListWithdrawals(ctx context.Context, tenantID, tenantUserID uuid.UUID, status string, limit, offset int) ([]entity.Withdrawal, int64, error) {
	return nil, 0, nil
}

func (m *mockWalletService) ListNeedsReviewWithdrawals(ctx context.Context, tenantID *uuid.UUID, limit, offset int) ([]entity.Withdrawal, int64, error) {
	return nil, 0, nil
}

func (m *mockWalletService) AdminReviewWithdrawal(ctx context.Context, withdrawalID uuid.UUID, adminID uuid.UUID, approve bool, reason string) (*entity.Withdrawal, error) {
	return nil, nil
}

func (m *mockWalletService) ListLedgers(ctx context.Context, tenantID, tenantUserID uuid.UUID, ledgerType string, limit, offset int) ([]entity.WalletLedger, int64, error) {
	return nil, 0, nil
}

func TestWithdrawalStatusWorker_ConfirmedAndFailed(t *testing.T) {
	memBus := messaging.NewMemoryBus()
	mockSvc := &mockWalletService{}
	statusWorker := worker.NewWithdrawalStatusWorker(memBus, mockSvc, nil, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := statusWorker.Start(ctx); err != nil {
		t.Fatalf("failed to start status worker: %v", err)
	}

	wID := uuid.New()
	txHash := "0x9c1fe2a4b8893e"
	blockNum := int64(45000100)

	// 1. Emit CONFIRMED status update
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

	// Wait briefly for in-memory bus dispatch
	time.Sleep(50 * time.Millisecond)

	if mockSvc.confirmedID != wID {
		t.Errorf("expected confirmed ID %s, got %s", wID, mockSvc.confirmedID)
	}
	if mockSvc.confirmedBlock != blockNum {
		t.Errorf("expected block %d, got %d", blockNum, mockSvc.confirmedBlock)
	}
	if mockSvc.confirmedTxHash != txHash {
		t.Errorf("expected txHash %s, got %s", txHash, mockSvc.confirmedTxHash)
	}

	// 2. Emit FAILED status update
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

	if mockSvc.failedID != failedWID {
		t.Errorf("expected failed ID %s, got %s", failedWID, mockSvc.failedID)
	}
	if mockSvc.failedReason != reason {
		t.Errorf("expected failed reason %s, got %s", reason, mockSvc.failedReason)
	}
}
