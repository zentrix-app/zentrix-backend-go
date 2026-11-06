package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
)

const (
	// DefaultWorkerCount is the fallback worker pool size if <= 0 is provided.
	DefaultWorkerCount = 5
	// DefaultQueueSize is the fallback buffer capacity for the job channel if <= 0 is provided.
	DefaultQueueSize = 100
	// DefaultJobTimeout is the maximum time allowed for dispatching a single notification.
	DefaultJobTimeout = 30 * time.Second
)

var (
	// ErrWorkerStopped is returned when an operation is attempted on a stopped worker.
	ErrWorkerStopped = errors.New("notification worker is stopped")
	// ErrWorkerAlreadyStarted is returned when Start() is called more than once.
	ErrWorkerAlreadyStarted = errors.New("notification worker already started")
)

// NotificationWorker manages a bounded concurrency worker pool consuming notification events from messaging.
type NotificationWorker struct {
	subscriber  messaging.Subscriber
	notifSvc    service.NotificationService
	topic       string
	groupID     string
	workerCount int
	queueSize   int
	jobs        chan *contracts.NotificationEvent
	wg          sync.WaitGroup
	stopOnce    sync.Once
	stopCh      chan struct{}
	logger      logger.Logger

	// Concurrency and lifecycle state
	mu         sync.RWMutex
	started    atomic.Bool
	stopped    bool
	baseCtx    context.Context
	jobTimeout time.Duration
}

// NewNotificationWorker constructs a NotificationWorker with configurable concurrency and queue size.
// It supports both:
// 1. Full 7-parameter call: NewNotificationWorker(sub, notifSvc, topic, groupID, workerCount, queueSize, log)
// 2. Backward-compatible 5-parameter call: NewNotificationWorker(sub, notifSvc, topic, groupID, log)
func NewNotificationWorker(
	sub messaging.Subscriber,
	notifSvc service.NotificationService,
	topic string,
	groupID string,
	firstArg any,
	rest ...any,
) *NotificationWorker {
	workerCount := DefaultWorkerCount
	queueSize := DefaultQueueSize
	var log logger.Logger

	if wc, ok := firstArg.(int); ok {
		workerCount = wc
		if len(rest) > 0 {
			if qs, ok := rest[0].(int); ok {
				queueSize = qs
			}
		}
		if len(rest) > 1 {
			if l, ok := rest[1].(logger.Logger); ok {
				log = l
			}
		}
	} else if l, ok := firstArg.(logger.Logger); ok {
		log = l
		if len(rest) > 0 {
			if wc, ok := rest[0].(int); ok {
				workerCount = wc
			}
		}
		if len(rest) > 1 {
			if qs, ok := rest[1].(int); ok {
				queueSize = qs
			}
		}
	}

	if workerCount <= 0 {
		workerCount = DefaultWorkerCount
	}
	if queueSize <= 0 {
		queueSize = DefaultQueueSize
	}

	return &NotificationWorker{
		subscriber:  sub,
		notifSvc:    notifSvc,
		topic:       topic,
		groupID:     groupID,
		workerCount: workerCount,
		queueSize:   queueSize,
		jobs:        make(chan *contracts.NotificationEvent, queueSize),
		stopCh:      make(chan struct{}),
		logger:      log,
		jobTimeout:  DefaultJobTimeout,
	}
}

// Start begins processing by launching the bounded worker goroutine pool and subscribing to the messaging topic.
func (w *NotificationWorker) Start(ctx context.Context) error {
	w.mu.RLock()
	if w.stopped {
		w.mu.RUnlock()
		return ErrWorkerStopped
	}
	w.mu.RUnlock()

	if !w.started.CompareAndSwap(false, true) {
		return ErrWorkerAlreadyStarted
	}

	if ctx == nil {
		ctx = context.Background()
	}
	w.baseCtx = ctx

	// 1. Spawn bounded worker goroutines
	for i := 0; i < w.workerCount; i++ {
		w.wg.Add(1)
		go w.workerLoop(i)
	}

	// 2. Guard against nil subscriber (e.g. test or offline mode)
	if w.subscriber == nil {
		if w.logger != nil {
			w.logger.Warn("messaging subscriber is nil, notification worker will not start consuming")
		}
		return nil
	}

	// 3. Subscribe to Kafka / message broker topic
	err := w.subscriber.Subscribe(ctx, w.topic, w.groupID, w.handleMessage)
	if err != nil {
		if w.logger != nil {
			w.logger.Error("failed to subscribe notification worker to topic",
				logger.Error(err),
				logger.String("topic", w.topic),
				logger.String("group_id", w.groupID),
			)
		}
		w.Stop()
		return fmt.Errorf("subscribe to topic %s: %w", w.topic, err)
	}

	if w.logger != nil {
		w.logger.Info("notification worker started",
			logger.String("topic", w.topic),
			logger.String("group_id", w.groupID),
			logger.Int("workers", w.workerCount),
			logger.Int("queue_size", w.queueSize),
		)
	}

	return nil
}

// handleMessage receives raw Kafka payloads, deserializes them, and enqueues to the bounded channel with backpressure.
func (w *NotificationWorker) handleMessage(msgCtx context.Context, key string, payload []byte) error {
	var event contracts.NotificationEvent
	if err := json.Unmarshal(payload, &event); err != nil {
		if w.logger != nil {
			w.logger.Error("failed to unmarshal notification event payload",
				logger.Error(err),
				logger.String("payload", string(payload)),
			)
		}
		return nil // Drop malformed event to avoid blocking partition
	}

	if w.logger != nil {
		w.logger.Info("received notification event",
			logger.String("event_id", event.ID),
			logger.String("template", string(event.Template)),
			logger.String("channel", string(event.Channel)),
			logger.String("recipient", event.Recipient),
		)
	}

	// Guard against enqueueing if worker is already stopping
	w.mu.RLock()
	if w.stopped {
		w.mu.RUnlock()
		return ErrWorkerStopped
	}

	var msgDone <-chan struct{}
	if msgCtx != nil {
		msgDone = msgCtx.Done()
	}

	var baseDone <-chan struct{}
	if w.baseCtx != nil {
		baseDone = w.baseCtx.Done()
	}

	// Bounded enqueue with backpressure and cancellation handling
	select {
	case w.jobs <- &event:
		w.mu.RUnlock()
		return nil
	case <-msgDone:
		w.mu.RUnlock()
		return msgCtx.Err()
	case <-baseDone:
		w.mu.RUnlock()
		return w.baseCtx.Err()
	case <-w.stopCh:
		w.mu.RUnlock()
		return ErrWorkerStopped
	}
}

// workerLoop is the execution loop for each worker goroutine in the bounded pool.
func (w *NotificationWorker) workerLoop(workerID int) {
	defer w.wg.Done()

	for event := range w.jobs {
		w.processEvent(event, workerID)
	}
}

// processEvent processes a single notification event with panic recovery and bounded timeout.
func (w *NotificationWorker) processEvent(event *contracts.NotificationEvent, workerID int) {
	if event == nil {
		return
	}

	defer func() {
		if r := recover(); r != nil {
			if w.logger != nil {
				w.logger.Error("worker recovered from panic while processing notification",
					logger.Int("worker_id", workerID),
					logger.String("event_id", event.ID),
					logger.Any("panic", r),
				)
			}
		}
	}()

	if w.notifSvc == nil {
		if w.logger != nil {
			w.logger.Warn("notification service is nil, skipping event", logger.String("event_id", event.ID))
		}
		return
	}

	timeout := w.jobTimeout
	if timeout <= 0 {
		timeout = DefaultJobTimeout
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if err := w.notifSvc.ProcessNotification(ctx, event); err != nil {
		if w.logger != nil {
			w.logger.Error("notification processing failed",
				logger.Int("worker_id", workerID),
				logger.Error(err),
				logger.String("event_id", event.ID),
				logger.String("template", string(event.Template)),
				logger.String("channel", string(event.Channel)),
			)
		}
		return
	}

	if w.logger != nil {
		w.logger.Info("notification event successfully processed",
			logger.Int("worker_id", workerID),
			logger.String("event_id", event.ID),
		)
	}
}

// Stop initiates a two-phase graceful drain: stops accepting new messages, closes the jobs channel,
// and blocks until all in-flight and queued jobs are fully processed. Safe to call concurrently and multiple times.
func (w *NotificationWorker) Stop() {
	w.stopOnce.Do(func() {
		if w.logger != nil {
			w.logger.Info("stopping notification worker, initiating graceful drain...")
		}

		// 1. Unblock any handleMessage goroutines waiting on full channel
		close(w.stopCh)

		// 2. Prevent any new sends to w.jobs, then close w.jobs to signal range loops to finish
		w.mu.Lock()
		w.stopped = true
		close(w.jobs)
		w.mu.Unlock()

		// 3. Wait for all active worker goroutines to drain w.jobs and exit
		w.wg.Wait()

		if w.logger != nil {
			w.logger.Info("notification worker stopped and all queued jobs drained")
		}
	})
}

// QueueLen returns the current number of buffered jobs awaiting processing.
func (w *NotificationWorker) QueueLen() int {
	return len(w.jobs)
}

// WorkerCount returns the configured number of worker goroutines.
func (w *NotificationWorker) WorkerCount() int {
	return w.workerCount
}

// QueueSize returns the buffer capacity of the job channel.
func (w *NotificationWorker) QueueSize() int {
	return w.queueSize
}

// IsRunning returns true if the worker has started and has not been stopped.
func (w *NotificationWorker) IsRunning() bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.started.Load() && !w.stopped
}

// SetJobTimeout overrides the per-job execution timeout.
func (w *NotificationWorker) SetJobTimeout(d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.jobTimeout = d
}
