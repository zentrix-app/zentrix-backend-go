package worker

import (
	"context"
	"sync"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/service"
)

type ConfirmationWorker struct {
	payoutSvc service.PayoutService
	interval  time.Duration
	timeout   time.Duration
	logger    logger.Logger
	stopCh    chan struct{}
	stopOnce  sync.Once
	wg        sync.WaitGroup
}

func NewConfirmationWorker(payoutSvc service.PayoutService, interval time.Duration, log logger.Logger) *ConfirmationWorker {
	return &ConfirmationWorker{
		payoutSvc: payoutSvc,
		interval:  interval,
		timeout:   30 * time.Second,
		logger:    log,
		stopCh:    make(chan struct{}),
	}
}

func (w *ConfirmationWorker) Start(ctx context.Context) {
	w.wg.Add(1)
	if w.logger != nil {
		w.logger.Info("confirmation worker started",
			logger.Duration(w.interval),
		)
	}

	go func() {
		defer w.wg.Done()
		ticker := time.NewTicker(w.interval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				if w.logger != nil {
					w.logger.Info("confirmation worker stopped via context cancellation")
				}
				return
			case <-w.stopCh:
				if w.logger != nil {
					w.logger.Info("confirmation worker stopped via stop channel")
				}
				return
			case <-ticker.C:
				w.pollConfirmations(ctx)
			}
		}
	}()
}

func (w *ConfirmationWorker) pollConfirmations(parentCtx context.Context) {
	checkCtx, cancel := context.WithTimeout(parentCtx, w.timeout)
	defer cancel()

	w.payoutSvc.CheckPendingConfirmations(checkCtx)
}

func (w *ConfirmationWorker) Stop() {
	w.stopOnce.Do(func() {
		close(w.stopCh)
	})
	w.wg.Wait()
}
