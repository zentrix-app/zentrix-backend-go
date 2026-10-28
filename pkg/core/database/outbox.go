package database

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	OutboxStatusPending   = "PENDING"
	OutboxStatusPublished = "PUBLISHED"
	OutboxStatusFailed    = "FAILED"

	// OutboxMaxRetries is how many publish attempts a message gets before it is
	// parked as FAILED for manual inspection.
	OutboxMaxRetries = 20
)

// OutboxMessage represents a persistent record for the Transactional Outbox pattern.
type OutboxMessage struct {
	ID          uuid.UUID  `gorm:"type:uuid;primaryKey" json:"id"`
	Service     string     `gorm:"size:64;not null;index" json:"service"`
	Topic       string     `gorm:"size:120;not null;index" json:"topic"`
	Key         string     `gorm:"size:120;not null" json:"key"`
	Payload     []byte     `gorm:"type:bytea;not null" json:"payload"`
	Status      string     `gorm:"size:24;not null;default:'PENDING';index" json:"status"`
	RetryCount  int        `gorm:"not null;default:0" json:"retry_count"`
	LastError   *string    `gorm:"type:text" json:"last_error,omitempty"`
	CreatedAt   time.Time  `gorm:"not null;autoCreateTime;index" json:"created_at"`
	PublishedAt *time.Time `json:"published_at,omitempty"`
}

func (OutboxMessage) TableName() string {
	return "outbox_messages"
}

// PublishFunc publishes a single outbox message.
type PublishFunc func(ctx context.Context, msg *OutboxMessage) error

// OutboxRepository abstracts database operations on the outbox table.
type OutboxRepository interface {
	// Save inserts msg. Pass the business transaction as tx so the message is
	// committed atomically with the state change it describes; a nil tx writes
	// outside any transaction.
	Save(ctx context.Context, tx *gorm.DB, msg *OutboxMessage) error
	// PublishPending claims up to limit pending messages (rows locked with
	// SKIP LOCKED, so concurrent workers never publish the same row), publishes
	// them and records the outcome in the same transaction.
	PublishPending(ctx context.Context, service string, limit int, publish PublishFunc) (BatchResult, error)
	GetOutboxStats(ctx context.Context, service string) (pendingCount int64, oldestAgeSeconds int64, err error)
}

// BatchResult summarises one PublishPending call.
type BatchResult struct {
	Published int
	Failed    int
	Deferred  int
}

type outboxRepository struct {
	db *gorm.DB
}

// NewOutboxRepository constructs an OutboxRepository.
func NewOutboxRepository(db *gorm.DB) OutboxRepository {
	return &outboxRepository{db: db}
}

func (r *outboxRepository) Save(ctx context.Context, tx *gorm.DB, msg *OutboxMessage) error {
	db := r.db
	if tx != nil {
		db = tx
	}
	if msg.ID == uuid.Nil {
		msg.ID = uuid.New()
	}
	if msg.Status == "" {
		msg.Status = OutboxStatusPending
	}
	return db.WithContext(ctx).Create(msg).Error
}

func (r *outboxRepository) PublishPending(ctx context.Context, service string, limit int, publish PublishFunc) (BatchResult, error) {
	var result BatchResult
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var items []*OutboxMessage
		if err := tx.
			Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Where("service = ? AND status = ?", service, OutboxStatusPending).
			Order("created_at ASC").
			Limit(limit).
			Find(&items).Error; err != nil {
			return fmt.Errorf("claim outbox messages: %w", err)
		}

		outcomes := publishInOrder(ctx, items, publish)
		now := time.Now().UTC()
		for _, o := range outcomes {
			switch {
			case o.deferred:
				result.Deferred++
			case o.err == nil:
				result.Published++
				if err := tx.Model(&OutboxMessage{}).Where("id = ?", o.msg.ID).Updates(map[string]any{
					"status":       OutboxStatusPublished,
					"published_at": now,
					"last_error":   nil,
				}).Error; err != nil {
					return fmt.Errorf("mark outbox %s published: %w", o.msg.ID, err)
				}
			default:
				result.Failed++
				status := OutboxStatusPending
				if o.msg.RetryCount+1 >= OutboxMaxRetries {
					status = OutboxStatusFailed
				}
				if err := tx.Model(&OutboxMessage{}).Where("id = ?", o.msg.ID).Updates(map[string]any{
					"status":      status,
					"retry_count": gorm.Expr("retry_count + 1"),
					"last_error":  o.err.Error(),
				}).Error; err != nil {
					return fmt.Errorf("mark outbox %s failed: %w", o.msg.ID, err)
				}
			}
		}
		return nil
	})
	return result, err
}

type publishOutcome struct {
	msg      *OutboxMessage
	err      error
	deferred bool
}

// publishInOrder publishes items in order. Once a message for a key fails,
// later messages with the same key are deferred to the next batch so
// consumers never see them out of order.
func publishInOrder(ctx context.Context, items []*OutboxMessage, publish PublishFunc) []publishOutcome {
	blocked := make(map[string]struct{})
	outcomes := make([]publishOutcome, 0, len(items))
	for _, item := range items {
		blockKey := item.Topic + "\x00" + item.Key
		if _, ok := blocked[blockKey]; ok {
			outcomes = append(outcomes, publishOutcome{msg: item, deferred: true})
			continue
		}
		err := publish(ctx, item)
		if err != nil {
			blocked[blockKey] = struct{}{}
		}
		outcomes = append(outcomes, publishOutcome{msg: item, err: err})
	}
	return outcomes
}

func (r *outboxRepository) GetOutboxStats(ctx context.Context, service string) (int64, int64, error) {
	var count int64
	err := r.db.WithContext(ctx).
		Model(&OutboxMessage{}).
		Where("service = ? AND status = ?", service, OutboxStatusPending).
		Count(&count).Error
	if err != nil {
		return 0, 0, err
	}

	if count == 0 {
		return 0, 0, nil
	}

	var oldest OutboxMessage
	err = r.db.WithContext(ctx).
		Where("service = ? AND status = ?", service, OutboxStatusPending).
		Order("created_at ASC").
		Select("created_at").
		First(&oldest).Error
	if err != nil {
		return count, 0, nil
	}

	age := int64(time.Since(oldest.CreatedAt).Seconds())
	if age < 0 {
		age = 0
	}
	return count, age, nil
}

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
