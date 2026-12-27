package database

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
)

// DefaultOutboxMaxBackoff caps the delay between retries of one failing message.
const DefaultOutboxMaxBackoff = 5 * time.Minute

const (
	outboxStatsInterval = 10 * time.Second
	outboxStatsTimeout  = 5 * time.Second

	// outboxRetention keeps published messages for tracing an incident; the business tables hold the lasting record.
	outboxRetention = 7 * 24 * time.Hour
)

// OutboxWorker coordinates publishing outbox rows to a message broker and updating Prometheus metrics.
type OutboxWorker struct {
	service   string
	repo      OutboxRepository
	publisher messaging.Publisher
	metrics   *telemetry.Metrics
	pubTotal  *prometheus.CounterVec
	logger    logger.Logger
	interval  time.Duration
	batchSize int

	// Failed messages stay PENDING forever (schema.md 13d); backoff spaces out their retries.
	backoffBase time.Duration
	backoffMax  time.Duration
	now         func() time.Time
	backoffMu   sync.Mutex
	retryAt     map[uuid.UUID]time.Time

	statsInterval time.Duration
	// cancelBackground ends the backlog gauges and the clean-up.
	cancelBackground context.CancelFunc

	started  atomic.Bool
	stopOnce sync.Once
	stopCh   chan struct{}
	wg       sync.WaitGroup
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
	var pubTotal *prometheus.CounterVec
	if metrics != nil {
		pubTotal = metrics.GetOrCreateCounterVec(prometheus.CounterOpts{
			Name: "outbox_published_total",
			Help: "Total outbox publish attempts partitioned by service, topic, and status.",
		}, []string{"service", "topic", "status"})
	}
	return &OutboxWorker{
		service:   service,
		repo:      repo,
		publisher: publisher,
		metrics:   metrics,
		pubTotal:  pubTotal,
		logger:    log,
		interval:  interval,
		batchSize: 50,

		backoffBase: interval,
		backoffMax:  DefaultOutboxMaxBackoff,
		now:         time.Now,
		retryAt:     make(map[uuid.UUID]time.Time),

		statsInterval: outboxStatsInterval,

		stopCh: make(chan struct{}),
	}
}

// WithBatchSize configures the maximum number of pending messages claimed per cycle.
func (w *OutboxWorker) WithBatchSize(batchSize int) *OutboxWorker {
	if batchSize > 0 {
		w.batchSize = batchSize
	}
	return w
}

// WithBackoff configures the per-message retry delay (doubling from base up to max).
func (w *OutboxWorker) WithBackoff(base, max time.Duration) *OutboxWorker {
	if base > 0 {
		w.backoffBase = base
	}
	if max > 0 {
		w.backoffMax = max
	}
	return w
}

// Start launches the publishing loop and, apart from it, the clean-up and the backlog gauges: a stuck publish must not freeze them.
func (w *OutboxWorker) Start(ctx context.Context) {
	if !w.started.CompareAndSwap(false, true) {
		return
	}
	backgroundCtx, cancel := context.WithCancel(ctx)
	w.cancelBackground = cancel
	if w.metrics != nil {
		w.markStats()
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			w.reportStats(backgroundCtx)
		}()
	}
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		PruneLoop(backgroundCtx, func(ctx context.Context, limit int) (int64, error) {
			return w.repo.DeletePublished(ctx, w.service, time.Now().Add(-outboxRetention), limit)
		}, func(err error) {
			if w.logger != nil {
				w.logger.Warn("old outbox messages not deleted", logger.String("service", w.service), logger.Error(err))
			}
		})
	}()
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		ticker := time.NewTicker(w.interval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-w.stopCh:
				return
			case <-ticker.C:
				w.drain(ctx)
			}
		}
	}()
}

// drain publishes batch after batch until the backlog is gone, or Stop or ctx ends it between two batches.
func (w *OutboxWorker) drain(ctx context.Context) {
	for w.ProcessOnce(ctx) {
		select {
		case <-ctx.Done():
			return
		case <-w.stopCh:
			return
		default:
		}
	}
}

// Stop signals the worker loop to stop and waits for the in-flight batch.
// It is safe to call more than once, and before Start.
func (w *OutboxWorker) Stop() {
	w.stopOnce.Do(func() { close(w.stopCh) })
	if w.cancelBackground != nil {
		w.cancelBackground()
	}
	w.wg.Wait()
}

// ProcessOnce publishes a single batch. It returns true when more messages are probably waiting: the batch was full,
// and something was published, so a queue that only fails waits for the next tick.
func (w *OutboxWorker) ProcessOnce(ctx context.Context) bool {
	if w.publisher == nil {
		// Without a publisher, leave rows PENDING rather than marking them
		// published and losing them.
		return false
	}

	res, err := w.repo.PublishPending(ctx, w.service, w.batchSize, w.publishWithBackoff)
	w.pruneBackoff()
	if err != nil {
		if w.logger != nil {
			w.logger.WithContext(ctx).Error("outbox worker batch failed", logger.Error(err), logger.String("service", w.service))
		}
		return false
	}
	if res.Failed > 0 && w.logger != nil {
		w.logger.WithContext(ctx).Warn("outbox worker could not publish some messages",
			logger.String("service", w.service),
			logger.Int("failed", res.Failed),
			logger.Int("deferred", res.Deferred),
		)
	}
	return res.Published > 0 && res.Published+res.Failed+res.Deferred >= w.batchSize
}

// reportStats refreshes the backlog gauges until ctx ends.
func (w *OutboxWorker) reportStats(ctx context.Context) {
	ticker := time.NewTicker(w.statsInterval)
	defer ticker.Stop()
	for {
		w.updateStats(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *OutboxWorker) updateStats(ctx context.Context) {
	queryCtx, cancel := context.WithTimeout(ctx, outboxStatsTimeout)
	defer cancel()
	pendingCount, oldestAge, err := w.repo.GetOutboxStats(queryCtx, w.service)
	if err != nil {
		if ctx.Err() == nil && w.logger != nil {
			w.logger.WithContext(ctx).Warn("read outbox backlog failed, keeping the previous gauges", logger.String("service", w.service), logger.Error(err))
		}
		return
	}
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
	w.markStats()
}

func (w *OutboxWorker) markStats() {
	w.metrics.SetRawGauge(
		fmt.Sprintf("outbox_stats_last_success_timestamp_seconds{service=%q}", w.service),
		"When the outbox backlog was last read, or when the worker started",
		time.Now().Unix(),
	)
}

// publishWithBackoff defers a message still inside its retry delay.
func (w *OutboxWorker) publishWithBackoff(ctx context.Context, msg *OutboxMessage) error {
	now := w.now()
	w.backoffMu.Lock()
	next, waiting := w.retryAt[msg.ID]
	w.backoffMu.Unlock()
	if waiting && now.Before(next) {
		return ErrPublishDeferred
	}

	err := w.publisher.Publish(ctx, msg.Topic, msg.Key, msg.Payload)

	w.backoffMu.Lock()
	defer w.backoffMu.Unlock()
	if err == nil {
		delete(w.retryAt, msg.ID)
		if w.pubTotal != nil {
			w.pubTotal.WithLabelValues(w.service, msg.Topic, "success").Inc()
		}
		return nil
	}
	if w.pubTotal != nil {
		w.pubTotal.WithLabelValues(w.service, msg.Topic, "failed").Inc()
	}
	delay := w.backoffDelay(msg.RetryCount + 1)
	// A handler that knows when to try again overrides the exponential backoff.
	var retryErr *RetryAfterError
	if errors.As(err, &retryErr) && retryErr.Delay > 0 {
		delay = retryErr.Delay
	}
	w.retryAt[msg.ID] = now.Add(delay)
	if w.logger != nil {
		w.logger.WithContext(ctx).Error("outbox message publish failed, will retry",
			logger.String("service", w.service),
			logger.String("message_id", msg.ID.String()),
			logger.String("topic", msg.Topic),
			logger.String("key", msg.Key),
			logger.Int("attempt", msg.RetryCount+1),
			logger.String("retry_in", delay.String()),
			logger.Error(err),
		)
	}
	return &RetryAfterError{Err: err, Delay: delay}
}

// backoffDelay returns base*2^(attempt-1), capped at backoffMax.
func (w *OutboxWorker) backoffDelay(attempt int) time.Duration {
	delay := w.backoffBase
	for i := 1; i < attempt && delay < w.backoffMax; i++ {
		delay *= 2
	}
	if delay > w.backoffMax {
		delay = w.backoffMax
	}
	return delay
}

// pruneBackoff drops entries for messages no longer being retried here (e.g. published by another replica).
func (w *OutboxWorker) pruneBackoff() {
	cutoff := w.now().Add(-w.backoffMax)
	w.backoffMu.Lock()
	defer w.backoffMu.Unlock()
	for id, next := range w.retryAt {
		if next.Before(cutoff) {
			delete(w.retryAt, id)
		}
	}
}
