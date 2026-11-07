package worker_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/worker"
)

type mockSubscriber struct {
	handler messaging.Handler
}

func (m *mockSubscriber) Subscribe(ctx context.Context, topic, group string, h messaging.Handler) error {
	m.handler = h
	return nil
}

func (m *mockSubscriber) Close() error {
	return nil
}

type mockPayoutWorkerService struct {
	mockConfirmationPayoutService
	processCalls  atomic.Int64
	lastProcessed *entity.WithdrawalRequestEvent
	processErr    error
}

func (m *mockPayoutWorkerService) ProcessWithdrawalRequest(ctx context.Context, req *entity.WithdrawalRequestEvent) error {
	m.processCalls.Add(1)
	m.lastProcessed = req
	return m.processErr
}

func TestPayoutWorker_NilSubscriber(t *testing.T) {
	log := newTestLogger()
	svc := &mockPayoutWorkerService{}
	w := worker.NewPayoutWorker(nil, svc, "topic", "group", log)

	err := w.Start(context.Background())
	if err != nil {
		t.Fatalf("expected nil error for nil subscriber, got %v", err)
	}
}

func TestPayoutWorker_SuccessfulProcessing(t *testing.T) {
	sub := &mockSubscriber{}
	log := newTestLogger()
	svc := &mockPayoutWorkerService{}
	w := worker.NewPayoutWorker(sub, svc, "withdrawals-requested", "payout-group", log)

	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("failed to start worker: %v", err)
	}

	withdrawalID := uuid.New()
	tenantID := uuid.New()
	event := entity.WithdrawalRequestEvent{
		WithdrawalID:   withdrawalID,
		TenantID:       tenantID,
		TenantUserID:   uuid.New(),
		RecipientEmail: "trader@example.com",
		ToAddress:      "0x1111111111111111111111111111111111111111",
		ReceiveAmount:  decimal.NewFromFloat(50.5),
		Network:        "BEP20",
	}

	payload, err := json.Marshal(event)
	if err != nil {
		t.Fatalf("failed to marshal event: %v", err)
	}

	handlerErr := sub.handler(context.Background(), withdrawalID.String(), payload)
	if handlerErr != nil {
		t.Fatalf("expected nil error from handler on success, got: %v", handlerErr)
	}

	if svc.processCalls.Load() != 1 {
		t.Fatalf("expected ProcessWithdrawalRequest to be called 1 time, got %d", svc.processCalls.Load())
	}
	if svc.lastProcessed.WithdrawalID != withdrawalID {
		t.Errorf("expected withdrawalID %s, got %s", withdrawalID, svc.lastProcessed.WithdrawalID)
	}
}

func TestPayoutWorker_PoisonPill_MalformedJSON(t *testing.T) {
	sub := &mockSubscriber{}
	log := newTestLogger()
	svc := &mockPayoutWorkerService{}
	w := worker.NewPayoutWorker(sub, svc, "withdrawals-requested", "payout-group", log)

	_ = w.Start(context.Background())

	// Malformed JSON must return nil (commit and drop)
	err := sub.handler(context.Background(), "invalid-key", []byte("{not-a-json"))
	if err != nil {
		t.Fatalf("expected nil error for malformed json (poison pill drop), got: %v", err)
	}

	if svc.processCalls.Load() != 0 {
		t.Fatalf("expected service not to be called for poison pill, got %d calls", svc.processCalls.Load())
	}
}

func TestPayoutWorker_PoisonPills_SemanticValidation(t *testing.T) {
	testCases := []struct {
		name  string
		event entity.WithdrawalRequestEvent
	}{
		{
			name: "Nil WithdrawalID",
			event: entity.WithdrawalRequestEvent{
				WithdrawalID:  uuid.Nil,
				TenantID:      uuid.New(),
				ToAddress:     "0x123",
				ReceiveAmount: decimal.NewFromInt(10),
			},
		},
		{
			name: "Nil TenantID",
			event: entity.WithdrawalRequestEvent{
				WithdrawalID:  uuid.New(),
				TenantID:      uuid.Nil,
				ToAddress:     "0x123",
				ReceiveAmount: decimal.NewFromInt(10),
			},
		},
		{
			name: "Empty ToAddress",
			event: entity.WithdrawalRequestEvent{
				WithdrawalID:  uuid.New(),
				TenantID:      uuid.New(),
				ToAddress:     "",
				ReceiveAmount: decimal.NewFromInt(10),
			},
		},
		{
			name: "Zero ReceiveAmount",
			event: entity.WithdrawalRequestEvent{
				WithdrawalID:  uuid.New(),
				TenantID:      uuid.New(),
				ToAddress:     "0x123",
				ReceiveAmount: decimal.Zero,
			},
		},
		{
			name: "Negative ReceiveAmount",
			event: entity.WithdrawalRequestEvent{
				WithdrawalID:  uuid.New(),
				TenantID:      uuid.New(),
				ToAddress:     "0x123",
				ReceiveAmount: decimal.NewFromInt(-5),
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			sub := &mockSubscriber{}
			log := newTestLogger()
			svc := &mockPayoutWorkerService{}
			w := worker.NewPayoutWorker(sub, svc, "withdrawals-requested", "payout-group", log)

			_ = w.Start(context.Background())

			payload, _ := json.Marshal(tc.event)
			err := sub.handler(context.Background(), tc.event.WithdrawalID.String(), payload)
			if err != nil {
				t.Fatalf("expected nil error (poison pill dropped), got %v", err)
			}

			if svc.processCalls.Load() != 0 {
				t.Fatalf("expected service not to be called for semantic poison pill, got %d calls", svc.processCalls.Load())
			}
		})
	}
}

func TestPayoutWorker_ProcessingError_PropagatedForRetry(t *testing.T) {
	sub := &mockSubscriber{}
	log := newTestLogger()
	svc := &mockPayoutWorkerService{
		processErr: errors.New("temporary database connection error"),
	}
	w := worker.NewPayoutWorker(sub, svc, "withdrawals-requested", "payout-group", log)

	_ = w.Start(context.Background())

	event := entity.WithdrawalRequestEvent{
		WithdrawalID:  uuid.New(),
		TenantID:      uuid.New(),
		ToAddress:     "0x1234567890123456789012345678901234567890",
		ReceiveAmount: decimal.NewFromInt(10),
	}
	payload, _ := json.Marshal(event)

	err := sub.handler(context.Background(), event.WithdrawalID.String(), payload)
	if err == nil {
		t.Fatal("expected error to be propagated for Kafka retry, got nil")
	}
	if err != svc.processErr {
		t.Fatalf("expected error %v, got %v", svc.processErr, err)
	}
}
