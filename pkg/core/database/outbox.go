package database

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
)

const (
	OutboxStatusPending   = "PENDING"
	OutboxStatusPublished = "PUBLISHED"
	OutboxStatusFailed    = "FAILED"

	// OutboxMaxRetries is how many publish attempts a message gets before it is
	// parked as FAILED for manual inspection.
	OutboxMaxRetries = 20
)

// DBTX abstracts database operations executed on a pool, connection, or transaction.
type DBTX interface {
	Exec(ctx context.Context, sql string, arguments ...any) (commandTag pgconn.CommandTag, err error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// OutboxMessage represents a persistent record for the Transactional Outbox pattern.
type OutboxMessage struct {
	ID          uuid.UUID  `json:"id" db:"id"`
	Service     string     `json:"service" db:"service"`
	Topic       string     `json:"topic" db:"topic"`
	Key         string     `json:"key" db:"key"`
	Payload     []byte     `json:"payload" db:"payload"`
	Status      string     `json:"status" db:"status"`
	RetryCount  int        `json:"retry_count" db:"retry_count"`
	LastError   *string    `json:"last_error,omitempty" db:"last_error"`
	CreatedAt   time.Time  `json:"created_at" db:"created_at"`
	PublishedAt *time.Time `json:"published_at,omitempty" db:"published_at"`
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
	// directly to the database pool.
	Save(ctx context.Context, tx DBTX, msg *OutboxMessage) error
	// PublishPending claims up to limit pending messages (rows locked with
	// FOR UPDATE SKIP LOCKED, so concurrent workers never publish the same row),
	// publishes them, and records the outcome in the same transaction.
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
	pool *pgxpool.Pool
}

// NewOutboxRepository constructs an OutboxRepository using pgxpool.
func NewOutboxRepository(pool *pgxpool.Pool) OutboxRepository {
	return &outboxRepository{pool: pool}
}

func (r *outboxRepository) Save(ctx context.Context, tx DBTX, msg *OutboxMessage) error {
	var fallback DBTX
	if r.pool != nil {
		fallback = r.pool
	}
	exec := ResolveExecutor(ctx, fallback, tx)
	if exec == nil {
		return errors.New("outbox: nil db executor")
	}
	if msg.ID == uuid.Nil {
		msg.ID = uuid.New()
	}
	if msg.Status == "" {
		msg.Status = OutboxStatusPending
	}
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now().UTC()
	}

	query := `
		INSERT INTO outbox_messages (
			id, service, topic, key, payload, status, retry_count, last_error, created_at, published_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`

	_, err := exec.Exec(ctx, query,
		msg.ID,
		msg.Service,
		msg.Topic,
		msg.Key,
		msg.Payload,
		msg.Status,
		msg.RetryCount,
		msg.LastError,
		msg.CreatedAt,
		msg.PublishedAt,
	)
	if err != nil {
		return fmt.Errorf("outbox save: %w", err)
	}
	return nil
}

func (r *outboxRepository) PublishPending(ctx context.Context, service string, limit int, publish PublishFunc) (BatchResult, error) {
	var result BatchResult
	if r.pool == nil {
		return result, errors.New("outbox: nil pool")
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return result, fmt.Errorf("claim outbox messages: begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	selectQuery := `
		SELECT id, service, topic, key, payload, status, retry_count, last_error, created_at, published_at
		FROM outbox_messages
		WHERE service = $1 AND status = $2
		ORDER BY created_at ASC
		LIMIT $3
		FOR UPDATE SKIP LOCKED`

	rows, err := tx.Query(ctx, selectQuery, service, OutboxStatusPending, limit)
	if err != nil {
		return result, fmt.Errorf("claim outbox messages: query: %w", err)
	}

	var items []*OutboxMessage
	for rows.Next() {
		var item OutboxMessage
		if err := rows.Scan(
			&item.ID,
			&item.Service,
			&item.Topic,
			&item.Key,
			&item.Payload,
			&item.Status,
			&item.RetryCount,
			&item.LastError,
			&item.CreatedAt,
			&item.PublishedAt,
		); err != nil {
			rows.Close()
			return result, fmt.Errorf("claim outbox messages: scan: %w", err)
		}
		items = append(items, &item)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return result, fmt.Errorf("claim outbox messages: rows error: %w", err)
	}

	if len(items) == 0 {
		if err := tx.Commit(ctx); err != nil {
			return result, fmt.Errorf("commit empty outbox batch: %w", err)
		}
		return result, nil
	}

	outcomes := publishInOrder(ctx, items, publish)
	now := time.Now().UTC()
	batch := &pgx.Batch{}

	for _, o := range outcomes {
		switch {
		case o.deferred:
			result.Deferred++
		case o.err == nil:
			result.Published++
			batch.Queue(`
				UPDATE outbox_messages
				SET status = $1, published_at = $2, last_error = NULL
				WHERE id = $3`,
				OutboxStatusPublished, now, o.msg.ID,
			)
		default:
			result.Failed++
			status := OutboxStatusPending
			if o.msg.RetryCount+1 >= OutboxMaxRetries {
				status = OutboxStatusFailed
			}
			errMsg := o.err.Error()
			batch.Queue(`
				UPDATE outbox_messages
				SET status = $1, retry_count = retry_count + 1, last_error = $2
				WHERE id = $3`,
				status, errMsg, o.msg.ID,
			)
		}
	}

	if batch.Len() > 0 {
		br := tx.SendBatch(ctx, batch)
		for i := 0; i < batch.Len(); i++ {
			if _, err := br.Exec(); err != nil {
				_ = br.Close()
				return result, fmt.Errorf("mark outbox outcomes: %w", err)
			}
		}
		if err := br.Close(); err != nil {
			return result, fmt.Errorf("close outbox batch: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return result, fmt.Errorf("commit outbox tx: %w", err)
	}

	return result, nil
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
	if r.pool == nil {
		return 0, 0, errors.New("outbox: nil pool")
	}

	var count int64
	var oldestCreatedAt *time.Time

	query := `
		SELECT COUNT(*), MIN(created_at)
		FROM outbox_messages
		WHERE service = $1 AND status = $2`

	err := r.pool.QueryRow(ctx, query, service, OutboxStatusPending).Scan(&count, &oldestCreatedAt)
	if err != nil {
		return 0, 0, fmt.Errorf("get outbox stats: %w", err)
	}

	if count == 0 || oldestCreatedAt == nil {
		return 0, 0, nil
	}

	age := int64(time.Since(*oldestCreatedAt).Seconds())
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
