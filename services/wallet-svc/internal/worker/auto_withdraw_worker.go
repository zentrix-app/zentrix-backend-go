package worker

import (
	"context"
	"sync"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

// AutoWithdrawRunner processes every user due for an automatic withdrawal once.
type AutoWithdrawRunner interface {
	RunOnce(ctx context.Context) error
}

// AutoWithdrawWorker runs the runner on a fixed interval.
type AutoWithdrawWorker struct {
	runner   AutoWithdrawRunner
	interval time.Duration
	logger   logger.Logger
	mu       sync.Mutex
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

func NewAutoWithdrawWorker(runner AutoWithdrawRunner, interval time.Duration, log logger.Logger) *AutoWithdrawWorker {
	if log == nil {
		log = logger.NewNopLogger()
	}
	return &AutoWithdrawWorker{runner: runner, interval: interval, logger: log}
}

func (w *AutoWithdrawWorker) Start(ctx context.Context) {
	w.mu.Lock()
	ctx, w.cancel = context.WithCancel(ctx)
	w.mu.Unlock()
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		ticker := time.NewTicker(w.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := w.runner.RunOnce(ctx); err != nil && ctx.Err() == nil {
					w.logger.WithContext(ctx).Error("auto-withdraw cycle failed", logger.Error(err))
				}
			}
		}
	}()
}

// Stop ends the current cycle; an unfinished user is rolled back and picked up later.
func (w *AutoWithdrawWorker) Stop() {
	w.mu.Lock()
	if w.cancel != nil {
		w.cancel()
	}
	w.mu.Unlock()
	w.wg.Wait()
}
