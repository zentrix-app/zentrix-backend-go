package worker

import (
	"context"
	"sync"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/service"
)

// Poller calls one payout job at a fixed interval, never twice at the same time.
type Poller struct {
	name     string
	run      func(ctx context.Context)
	interval time.Duration
	timeout  time.Duration
	logger   logger.Logger
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

// NewConfirmationWorker settles broadcast payouts.
func NewConfirmationWorker(payoutSvc service.PayoutService, interval time.Duration, log logger.Logger) *Poller {
	return newPoller("confirmation worker", payoutSvc.CheckPendingConfirmations, interval, 30*time.Second, log)
}

// NewQueueWorker retries queued payouts. Each payout has its own time limit, so the cycle has none.
func NewQueueWorker(payoutSvc service.PayoutService, interval time.Duration, log logger.Logger) *Poller {
	return newPoller("payout queue worker", payoutSvc.ProcessQueue, interval, 0, log)
}

func newPoller(name string, run func(context.Context), interval, timeout time.Duration, log logger.Logger) *Poller {
	if log == nil {
		log = logger.NewNopLogger()
	}
	return &Poller{name: name, run: run, interval: interval, timeout: timeout, logger: log}
}

func (w *Poller) Start(ctx context.Context) {
	running, cancel := context.WithCancel(ctx)
	w.cancel = cancel
	if w.timeout == 0 {
		ctx = running
	}
	w.wg.Add(1)
	w.logger.WithContext(ctx).Info(w.name+" started", logger.Duration(w.interval))
	go func() {
		defer w.wg.Done()
		ticker := time.NewTicker(w.interval)
		defer ticker.Stop()
		for {
			select {
			case <-running.Done():
				w.logger.WithContext(ctx).Info(w.name + " stopped")
				return
			case <-ticker.C:
				w.poll(ctx)
			}
		}
	}()
}

func (w *Poller) poll(ctx context.Context) {
	if w.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, w.timeout)
		defer cancel()
	}
	w.run(ctx)
}

// Stop waits for the running job. A job without a time limit is cancelled first, and decides what it still completes.
func (w *Poller) Stop() {
	if w.cancel != nil {
		w.cancel()
	}
	w.wg.Wait()
}
