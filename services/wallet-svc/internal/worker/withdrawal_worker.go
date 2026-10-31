package worker

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

const (
	WithdrawalStatusTopic = "withdrawals-status-updated"
	WithdrawalStatusGroup = "wallet-withdrawal-status-group"
)

type WithdrawalStatusUpdateEvent struct {
	WithdrawalID  uuid.UUID  `json:"withdrawal_id"`
	Status        string     `json:"status"` // BROADCAST, CONFIRMED, FAILED, NEEDS_REVIEW
	TxHash        *string    `json:"tx_hash,omitempty"`
	BlockNumber   *int64     `json:"block_number,omitempty"`
	FailureReason *string    `json:"failure_reason,omitempty"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// WithdrawalStatusWorker consumes asynchronous status events published by payout-svc.
type WithdrawalStatusWorker struct {
	subscriber messaging.Subscriber
	walletSvc  service.WalletService
	db         database.DBTX
	logger     logger.Logger
}

// NewWithdrawalStatusWorker constructs a WithdrawalStatusWorker.
func NewWithdrawalStatusWorker(
	sub messaging.Subscriber,
	walletSvc service.WalletService,
	db database.DBTX,
	log logger.Logger,
) *WithdrawalStatusWorker {
	return &WithdrawalStatusWorker{
		subscriber: sub,
		walletSvc:  walletSvc,
		db:         db,
		logger:     log,
	}
}

// Start begins listening to the withdrawals-status-updated topic.
func (w *WithdrawalStatusWorker) Start(ctx context.Context) error {
	if w.subscriber == nil {
		return nil
	}

	return w.subscriber.Subscribe(ctx, WithdrawalStatusTopic, WithdrawalStatusGroup, func(msgCtx context.Context, key string, payload []byte) error {
		var event WithdrawalStatusUpdateEvent
		if err := json.Unmarshal(payload, &event); err != nil {
			if w.logger != nil {
				w.logger.Error("failed to unmarshal withdrawal status update event", logger.Error(err))
			}
			return nil
		}

		if w.logger != nil {
			w.logger.Info("received withdrawal status update from payout-svc",
				logger.String("withdrawal_id", event.WithdrawalID.String()),
				logger.String("status", event.Status),
			)
		}

		switch event.Status {
		case entity.WithdrawalStatusBroadcast:
			now := time.Now().UTC()
			if w.db != nil {
				const query = `
					UPDATE withdrawals
					SET status = $1, tx_hash = $2, broadcast_at = $3, updated_at = $4
					WHERE id = $5 AND status = $6
				`
				_, _ = w.db.Exec(msgCtx, query,
					entity.WithdrawalStatusBroadcast,
					event.TxHash,
					now,
					now,
					event.WithdrawalID,
					entity.WithdrawalStatusPending,
				)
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
				if w.logger != nil {
					w.logger.Error("failed to confirm withdrawal", logger.Error(err), logger.String("withdrawal_id", event.WithdrawalID.String()))
				}
				return err
			}

		case entity.WithdrawalStatusFailed:
			reason := "blockchain transaction failed or reverted"
			if event.FailureReason != nil && *event.FailureReason != "" {
				reason = *event.FailureReason
			}
			_, err := w.walletSvc.FailWithdrawal(msgCtx, event.WithdrawalID, reason)
			if err != nil {
				if w.logger != nil {
					w.logger.Error("failed to fail withdrawal", logger.Error(err), logger.String("withdrawal_id", event.WithdrawalID.String()))
				}
				return err
			}

		case entity.WithdrawalStatusNeedsReview:
			reason := "transaction timeout or requires manual review"
			if event.FailureReason != nil && *event.FailureReason != "" {
				reason = *event.FailureReason
			}
			if w.db != nil {
				const query = `
					UPDATE withdrawals
					SET status = $1, failure_reason = $2, updated_at = $3
					WHERE id = $4
				`
				_, _ = w.db.Exec(msgCtx, query,
					entity.WithdrawalStatusNeedsReview,
					reason,
					time.Now().UTC(),
					event.WithdrawalID,
				)
			}
		}

		return nil
	})
}

// Stop terminates the worker.
func (w *WithdrawalStatusWorker) Stop() {}
