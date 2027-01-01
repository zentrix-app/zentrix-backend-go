package worker

import (
	"context"
	"sync"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

// PollRunner does whatever is due now and may be called again after an error.
type PollRunner interface {
	RunOnce(ctx context.Context) error
}

// PollWorker runs the runner when it is woken and on a fixed interval, which covers a run that failed and a change nobody woke it for.
type PollWorker struct {
	runner   PollRunner
	failure  string
	interval time.Duration
	logger   logger.Logger
	wake     chan struct{}
	mu       sync.Mutex
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

// NewPollWorker logs failure when a run returns an error.
func NewPollWorker(runner PollRunner, interval time.Duration, failure string, log logger.Logger) *PollWorker {
	return &PollWorker{runner: runner, failure: failure, interval: interval, logger: log, wake: make(chan struct{}, 1)}
}

// Wake asks for a run soon; it never blocks.
func (w *PollWorker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default: // one is asked for already
	}
}

func (w *PollWorker) Start(ctx context.Context) {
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
				w.logger.WithContext(ctx).Error(w.failure, logger.Error(err))
			}
		}
	}()
}

// Stop ends the current run; unfinished work is rolled back and picked up later.
func (w *PollWorker) Stop() {
	w.mu.Lock()
	if w.cancel != nil {
		w.cancel()
	}
	w.mu.Unlock()
	w.wg.Wait()
}
