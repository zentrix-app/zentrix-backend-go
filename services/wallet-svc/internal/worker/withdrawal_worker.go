package worker

import (
	"context"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
	"gorm.io/gorm"
)

// ChainClient defines the contract to query blockchain node for transaction confirmation.
type ChainClient interface {
	GetTransactionReceipt(ctx context.Context, txHash string) (success bool, blockNumber int64, currentBlock int64, err error)
}

// WithdrawalMonitorWorker enforces Section 6 rules:
// - 15 block confirmation before marking CONFIRMED
// - Immediate refund to AvailableBalance if transaction reverted/failed
// - 2-hour timeout transitioning unresolved BROADCAST to NEEDS_REVIEW
type WithdrawalMonitorWorker struct {
	db          *gorm.DB
	walletSvc   service.WalletService
	chainClient ChainClient
	logger      logger.Logger
	interval    time.Duration
	stopCh      chan struct{}
}

// NewWithdrawalMonitorWorker constructs a WithdrawalMonitorWorker.
func NewWithdrawalMonitorWorker(
	db *gorm.DB,
	walletSvc service.WalletService,
	chainClient ChainClient,
	log logger.Logger,
	interval time.Duration,
) *WithdrawalMonitorWorker {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	return &WithdrawalMonitorWorker{
		db:          db,
		walletSvc:   walletSvc,
		chainClient: chainClient,
		logger:      log,
		interval:    interval,
		stopCh:      make(chan struct{}),
	}
}

// Start runs the periodic monitor loop in background.
func (w *WithdrawalMonitorWorker) Start(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(w.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-w.stopCh:
				return
			case <-ticker.C:
				w.CheckBroadcastedWithdrawals(ctx)
			}
		}
	}()
}

// Stop terminates the worker loop.
func (w *WithdrawalMonitorWorker) Stop() {
	close(w.stopCh)
}

// CheckBroadcastedWithdrawals scans all BROADCAST withdrawals and applies verification logic.
func (w *WithdrawalMonitorWorker) CheckBroadcastedWithdrawals(ctx context.Context) {
	var withdrawals []*entity.Withdrawal
	err := w.db.WithContext(ctx).
		Where("status = ? AND tx_hash IS NOT NULL", entity.WithdrawalStatusBroadcast).
		Find(&withdrawals).Error
	if err != nil {
		if w.logger != nil {
			w.logger.Error("failed to query broadcast withdrawals", logger.Error(err))
		}
		return
	}

	for _, item := range withdrawals {
		// 1. Timeout check: if > 2 hours in BROADCAST status, flag as NEEDS_REVIEW
		if item.BroadcastAt != nil && time.Since(*item.BroadcastAt) > 2*time.Hour {
			reason := "timeout waiting for 15-block confirmation (>2h)"
			_ = w.db.WithContext(ctx).
				Model(&entity.Withdrawal{}).
				Where("id = ? AND status = ?", item.ID, entity.WithdrawalStatusBroadcast).
				Updates(map[string]any{
					"status":         entity.WithdrawalStatusNeedsReview,
					"failure_reason": &reason,
				}).Error
			continue
		}

		if w.chainClient == nil || item.TxHash == nil {
			continue
		}

		// 2. Query blockchain receipt
		success, blockNum, currentBlock, queryErr := w.chainClient.GetTransactionReceipt(ctx, *item.TxHash)
		if queryErr != nil {
			// RPC error or reorg pending, keep pending without refunding per Section 6
			continue
		}

		if !success {
			// On-chain failure verified: refund to available balance
			_, _ = w.walletSvc.FailWithdrawal(ctx, item.ID, "on-chain transaction failed/reverted")
			continue
		}

		// 3. Check 15 blocks requirement
		if currentBlock-blockNum >= 15 {
			_, _ = w.walletSvc.ConfirmWithdrawal(ctx, item.ID, blockNum, *item.TxHash)
		}
	}
}
