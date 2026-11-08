package database

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
)

// OutboxWorker coordinates publishing outbox rows to a message broker and updating Prometheus metrics.
type OutboxWorker struct {
	service   string
	repo      OutboxRepository
	publisher messaging.Publisher
	metrics   *telemetry.Metrics
	logger    logger.Logger
	interval  time.Duration
	batchSize int

	started  atomic.Bool
	stopOnce sync.Once
	stopCh   chan struct{}
	doneCh   chan struct{}
}

// NewOutboxWorker creates an OutboxWorker.
func NewOutboxWorker(
	service string,
	repo OutboxRepository,
	publisher messaging.Publisher,
	metrics *telemetry.Metrics,
	log logger.Logger,
	interval time.Duration,
) *OutboxWorker {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	return &OutboxWorker{
		service:   service,
		repo:      repo,
		publisher: publisher,
		metrics:   metrics,
		logger:    log,
		interval:  interval,
		batchSize: 50,
		stopCh:    make(chan struct{}),
		doneCh:    make(chan struct{}),
	}
}

// WithBatchSize configures the maximum number of pending messages claimed per cycle.
func (w *OutboxWorker) WithBatchSize(batchSize int) *OutboxWorker {
	if batchSize > 0 {
		w.batchSize = batchSize
	}
	return w
}

// Start launches the worker in a background goroutine.
func (w *OutboxWorker) Start(ctx context.Context) {
	if !w.started.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer close(w.doneCh)
		ticker := time.NewTicker(w.interval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-w.stopCh:
				return
			case <-ticker.C:
				w.ProcessOnce(ctx)
			}
		}
	}()
}

// Stop signals the worker loop to stop and waits for the in-flight batch.
// It is safe to call more than once, and before Start.
func (w *OutboxWorker) Stop() {
	w.stopOnce.Do(func() { close(w.stopCh) })
	if w.started.Load() {
		<-w.doneCh
	}
}

// ProcessOnce processes a single batch and updates metrics.
func (w *OutboxWorker) ProcessOnce(ctx context.Context) {
	if w.publisher == nil {
		// Without a publisher, leave rows PENDING rather than marking them
		// published and losing them.
		return
	}

	res, err := w.repo.PublishPending(ctx, w.service, w.batchSize, func(ctx context.Context, msg *OutboxMessage) error {
		return w.publisher.Publish(ctx, msg.Topic, msg.Key, msg.Payload)
	})
	if err != nil {
		if w.logger != nil {
			w.logger.Error("outbox worker batch failed", logger.Error(err), logger.String("service", w.service))
		}
	} else if res.Failed > 0 && w.logger != nil {
		w.logger.Warn("outbox worker could not publish some messages",
			logger.String("service", w.service),
			logger.Int("failed", res.Failed),
			logger.Int("deferred", res.Deferred),
		)
	}

	// Update Prometheus gauges for production alerts:
	// - outbox_pending_messages{service="..."}
	// - outbox_oldest_pending_age_seconds{service="..."}
	if w.metrics != nil {
		pendingCount, oldestAge, statsErr := w.repo.GetOutboxStats(ctx, w.service)
		if statsErr == nil {
			w.metrics.SetRawGauge(
				fmt.Sprintf("outbox_pending_messages{service=%q}", w.service),
				"Number of unpublished messages in the outbox table",
				pendingCount,
			)
			w.metrics.SetRawGauge(
				fmt.Sprintf("outbox_oldest_pending_age_seconds{service=%q}", w.service),
				"Age in seconds of the oldest pending message in the outbox table",
				oldestAge,
			)
		}
	}
}
