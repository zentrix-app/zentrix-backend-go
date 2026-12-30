package worker

import (
	"context"
	"sync"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

// WaitingTradeRunner splits the trades that waited for a place in the tree (service.WaitingTradeService).
type WaitingTradeRunner interface {
	RunOnce(ctx context.Context) error
}

// WaitingTradesWorker runs the runner when it is woken and on a fixed interval, which covers a run that failed and an account
// that got its owner without any change of the tree.
type WaitingTradesWorker struct {
	runner   WaitingTradeRunner
	interval time.Duration
	logger   logger.Logger
	wake     chan struct{}
	mu       sync.Mutex
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

func NewWaitingTradesWorker(runner WaitingTradeRunner, interval time.Duration, log logger.Logger) *WaitingTradesWorker {
	return &WaitingTradesWorker{runner: runner, interval: interval, logger: log, wake: make(chan struct{}, 1)}
}

// Wake asks for a run soon; it never blocks.
func (w *WaitingTradesWorker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default: // one is asked for already
	}
}

func (w *WaitingTradesWorker) Start(ctx context.Context) {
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
			case <-w.wake:
			}
			if err := w.runner.RunOnce(ctx); err != nil && ctx.Err() == nil {
				w.logger.WithContext(ctx).Error("waiting trades not split, will retry", logger.Error(err))
			}
		}
	}()
}

// Stop ends the current run; an unfinished trade is rolled back and picked up later.
func (w *WaitingTradesWorker) Stop() {
	w.mu.Lock()
	if w.cancel != nil {
		w.cancel()
	}
	w.mu.Unlock()
	w.wg.Wait()
}
