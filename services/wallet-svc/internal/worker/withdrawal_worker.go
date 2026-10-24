package worker

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
	"gorm.io/gorm"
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
	db         *gorm.DB
	logger     logger.Logger
}

// NewWithdrawalStatusWorker constructs a WithdrawalStatusWorker.
func NewWithdrawalStatusWorker(
	sub messaging.Subscriber,
	walletSvc service.WalletService,
	db *gorm.DB,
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
				_ = w.db.WithContext(msgCtx).Model(&entity.Withdrawal{}).
					Where("id = ? AND status = ?", event.WithdrawalID, entity.WithdrawalStatusPending).
					Updates(map[string]interface{}{
						"status":       entity.WithdrawalStatusBroadcast,
						"tx_hash":      event.TxHash,
						"broadcast_at": &now,
					}).Error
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
				_ = w.db.WithContext(msgCtx).Model(&entity.Withdrawal{}).
					Where("id = ?", event.WithdrawalID).
					Updates(map[string]interface{}{
						"status":         entity.WithdrawalStatusNeedsReview,
						"failure_reason": &reason,
					}).Error
			}
		}

		return nil
	})
}

// Stop terminates the worker.
func (w *WithdrawalStatusWorker) Stop() {}
