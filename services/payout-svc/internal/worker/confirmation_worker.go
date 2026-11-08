package worker

import (
	"context"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/service"
)

type ConfirmationWorker struct {
	payoutSvc service.PayoutService
	interval  time.Duration
	logger    logger.Logger
	stopCh    chan struct{}
}

func NewConfirmationWorker(payoutSvc service.PayoutService, interval time.Duration, log logger.Logger) *ConfirmationWorker {
	return &ConfirmationWorker{
		payoutSvc: payoutSvc,
		interval:  interval,
		logger:    log,
		stopCh:    make(chan struct{}),
	}
}

func (w *ConfirmationWorker) Start(ctx context.Context) {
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
				if w.payoutSvc.GetTrackedCount() > 0 {
					w.payoutSvc.CheckPendingConfirmations(ctx)
				}
			}
		}
	}()
}

func (w *ConfirmationWorker) Stop() {
	close(w.stopCh)
}
