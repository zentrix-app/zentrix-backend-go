package database

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"gorm.io/gorm"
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

// OutboxRepository abstracts database operations on the outbox table.
type OutboxRepository interface {
	Save(ctx context.Context, tx *gorm.DB, msg *OutboxMessage) error
	FetchPending(ctx context.Context, service string, limit int) ([]*OutboxMessage, error)
	MarkPublished(ctx context.Context, id uuid.UUID) error
	MarkFailed(ctx context.Context, id uuid.UUID, lastErr string) error
	GetOutboxStats(ctx context.Context, service string) (pendingCount int64, oldestAgeSeconds int64, err error)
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
		msg.Status = "PENDING"
	}
	return db.WithContext(ctx).Create(msg).Error
}

func (r *outboxRepository) FetchPending(ctx context.Context, service string, limit int) ([]*OutboxMessage, error) {
	var items []*OutboxMessage
	err := r.db.WithContext(ctx).
		Where("service = ? AND status = ?", service, "PENDING").
		Order("created_at ASC").
		Limit(limit).
		Find(&items).Error
	return items, err
}

func (r *outboxRepository) MarkPublished(ctx context.Context, id uuid.UUID) error {
	now := time.Now().UTC()
	return r.db.WithContext(ctx).
		Model(&OutboxMessage{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"status":       "PUBLISHED",
			"published_at": &now,
			"last_error":   nil,
		}).Error
}

func (r *outboxRepository) MarkFailed(ctx context.Context, id uuid.UUID, lastErr string) error {
	return r.db.WithContext(ctx).
		Model(&OutboxMessage{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"status":      "FAILED",
			"retry_count": gorm.Expr("retry_count + 1"),
			"last_error":  lastErr,
		}).Error
}

func (r *outboxRepository) GetOutboxStats(ctx context.Context, service string) (int64, int64, error) {
	var count int64
	err := r.db.WithContext(ctx).
		Model(&OutboxMessage{}).
		Where("service = ? AND status = ?", service, "PENDING").
		Count(&count).Error
	if err != nil {
		return 0, 0, err
	}

	if count == 0 {
		return 0, 0, nil
	}

	var oldest OutboxMessage
	err = r.db.WithContext(ctx).
		Where("service = ? AND status = ?", service, "PENDING").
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
	stopCh    chan struct{}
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
		stopCh:    make(chan struct{}),
	}
}

// Start launches the worker in a background goroutine.
func (w *OutboxWorker) Start(ctx context.Context) {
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
				w.ProcessOnce(ctx)
			}
		}
	}()
}

// Stop cleanly signals the worker loop to stop.
func (w *OutboxWorker) Stop() {
	close(w.stopCh)
}

// ProcessOnce processes a single batch and updates metrics.
func (w *OutboxWorker) ProcessOnce(ctx context.Context) {
	// 1. Fetch pending messages
	items, err := w.repo.FetchPending(ctx, w.service, 50)
	if err != nil {
		if w.logger != nil {
			w.logger.Error("outbox worker fetch pending failed", logger.Error(err))
		}
		return
	}

	// 2. Publish each message
	for _, item := range items {
		if w.publisher != nil {
			pubErr := w.publisher.Publish(ctx, item.Topic, item.Key, item.Payload)
			if pubErr != nil {
				_ = w.repo.MarkFailed(ctx, item.ID, pubErr.Error())
				continue
			}
		}
		_ = w.repo.MarkPublished(ctx, item.ID)
	}

	// 3. Update Prometheus gauges for production alerts:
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
