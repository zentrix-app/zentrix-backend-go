package worker

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

const (
	WithdrawalStatusTopic = contracts.TopicWithdrawalsStatusUpdated
	WithdrawalStatusGroup = "wallet-withdrawal-status-group"
)

type WithdrawalStatusUpdateEvent = contracts.WithdrawalStatusUpdateEvent

// WithdrawalStatusWorker consumes asynchronous status events published by payout-svc.
type WithdrawalStatusWorker struct {
	subscriber messaging.Subscriber
	walletSvc  service.WalletService
	logger     logger.Logger
	cancel     context.CancelFunc
	mu         sync.Mutex
}

// NewWithdrawalStatusWorker constructs a WithdrawalStatusWorker.
func NewWithdrawalStatusWorker(
	sub messaging.Subscriber,
	walletSvc service.WalletService,
	log logger.Logger,
) *WithdrawalStatusWorker {
	return &WithdrawalStatusWorker{
		subscriber: sub,
		walletSvc:  walletSvc,
		logger:     log,
	}
}

// Start begins listening to the withdrawals-status-updated topic.
func (w *WithdrawalStatusWorker) Start(ctx context.Context) error {
	if w.subscriber == nil {
		return nil
	}
	w.mu.Lock()
	ctx, w.cancel = context.WithCancel(ctx)
	w.mu.Unlock()

	return w.subscriber.Subscribe(ctx, WithdrawalStatusTopic, WithdrawalStatusGroup, func(msgCtx context.Context, key string, payload []byte) error {
		var event WithdrawalStatusUpdateEvent
		if err := json.Unmarshal(payload, &event); err != nil {
			if w.logger != nil {
				w.logger.WithContext(msgCtx).Error("failed to unmarshal withdrawal status update event", logger.Error(err))
			}
			return nil
		}

		if w.logger != nil {
			w.logger.WithContext(msgCtx).Info("received withdrawal status update from payout-svc",
				logger.String("withdrawal_id", event.WithdrawalID.String()),
				logger.String("status", event.Status),
			)
		}

		switch event.Status {
		case entity.WithdrawalStatusBroadcast:
			if err := w.walletSvc.BroadcastWithdrawal(msgCtx, event.WithdrawalID, event.TxHash); err != nil {
				if !errors.Is(err, repository.ErrWithdrawalStateConflict) {
					return err
				}
			}

		case entity.WithdrawalStatusConfirmed:
			blockNum := int64(0)
			if event.BlockNumber != nil {
				blockNum = *event.BlockNumber
			}
			txHash := ""
			if event.TxHash != nil {
				txHash = *event.TxHash
			}
			_, err := w.walletSvc.ConfirmWithdrawal(msgCtx, event.WithdrawalID, blockNum, txHash)
			if err != nil {
				return w.settleError(msgCtx, event, err)
			}

		case entity.WithdrawalStatusFailed:
			reason := "blockchain transaction failed or reverted"
			if event.FailureReason != nil && *event.FailureReason != "" {
				reason = *event.FailureReason
			}
			_, err := w.walletSvc.FailWithdrawal(msgCtx, event.WithdrawalID, reason)
			if err != nil {
				return w.settleError(msgCtx, event, err)
			}

		case entity.WithdrawalStatusNeedsReview:
			reason := "transaction timeout or requires manual review"
			if event.FailureReason != nil && *event.FailureReason != "" {
				reason = *event.FailureReason
			}
			if err := w.walletSvc.MarkWithdrawalNeedsReview(msgCtx, event.WithdrawalID, reason); err != nil {
				if w.logger != nil {
					w.logger.WithContext(msgCtx).Error("failed to mark withdrawal for review", logger.Error(err), logger.String("withdrawal_id", event.WithdrawalID.String()))
				}
				return err
			}
		}

		return nil
	})
}

// settleError commits events that can never apply (the withdrawal is already final or unknown),
// so they do not block the partition; everything else is retried.
func (w *WithdrawalStatusWorker) settleError(ctx context.Context, event WithdrawalStatusUpdateEvent, err error) error {
	permanent := errors.Is(err, service.ErrWithdrawalNotSettleable) || errors.Is(err, repository.ErrWithdrawalNotFound)
	if w.logger != nil {
		msg := "failed to settle withdrawal, will retry"
		if permanent {
			msg = "withdrawal status event conflicts with a final state, manual review required"
		}
		w.logger.WithContext(ctx).Error(msg, logger.Error(err), logger.String("withdrawal_id", event.WithdrawalID.String()), logger.String("status", event.Status))
	}
	if permanent {
		return nil
	}
	return err
}

// Stop terminates the worker.
func (w *WithdrawalStatusWorker) Stop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cancel != nil {
		w.cancel()
	}
}
