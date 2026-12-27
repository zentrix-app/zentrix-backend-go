package database

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

const (
	OutboxStatusPending   = "PENDING"
	OutboxStatusPublished = "PUBLISHED"
	// OutboxStatusFailed is legacy: messages are no longer parked, a failed publish stays PENDING
	// and is retried until it succeeds (outbox_oldest_pending_age_seconds alerts on a stuck one).
	OutboxStatusFailed = "FAILED"

	// outboxClaimLease bounds how long a claimed batch is hidden from sibling workers
	// while publishing outside the database transaction.
	outboxClaimLease     = 2 * time.Minute
	outboxOutcomeTimeout = 10 * time.Second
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
	// RequestID is the request that caused the event; Save takes it from ctx and handlers get it back in theirs.
	RequestID string `json:"request_id,omitempty" db:"request_id"`
}

// PublishFunc publishes a single outbox message.
type PublishFunc func(ctx context.Context, msg *OutboxMessage) error

// ErrPublishDeferred skips a message this cycle without counting an attempt; its key stays blocked.
var ErrPublishDeferred = errors.New("outbox: publish deferred")

// RetryAfterError wraps a publish failure with the duration to wait before
// claiming the message again (persisted via locked_until).
type RetryAfterError struct {
	Err   error
	Delay time.Duration
}

func (e *RetryAfterError) Error() string {
	if e == nil || e.Err == nil {
		return "outbox: retry after delay"
	}
	return e.Err.Error()
}

func (e *RetryAfterError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// OutboxRepository abstracts database operations on the outbox table.
type OutboxRepository interface {
	// Save inserts msg. Pass the business transaction as tx so the message is
	// committed atomically with the state change it describes; a nil tx writes
	// directly to the database pool.
	Save(ctx context.Context, tx DBTX, msg *OutboxMessage) error
	// SaveBatch inserts multiple messages efficiently using pgx.Batch when available.
	SaveBatch(ctx context.Context, tx DBTX, msgs []*OutboxMessage) error
	// PublishPending claims up to limit pending messages (rows locked with
	// FOR UPDATE SKIP LOCKED, so concurrent workers never publish the same row),
	// publishes them, and records the outcome in the same transaction.
	PublishPending(ctx context.Context, service string, limit int, publish PublishFunc) (BatchResult, error)
	GetOutboxStats(ctx context.Context, service string) (pendingCount int64, oldestAgeSeconds int64, err error)
	// DeletePublished removes up to limit messages of service published before the given time and returns how many.
	DeletePublished(ctx context.Context, service string, before time.Time, limit int) (int64, error)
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

type batchSender interface {
	SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults
}

// NewOutboxRepository constructs an OutboxRepository using pgxpool.
func NewOutboxRepository(pool *pgxpool.Pool) OutboxRepository {
	return &outboxRepository{pool: pool}
}

func (r *outboxRepository) Save(ctx context.Context, tx DBTX, msg *OutboxMessage) error {
	if msg == nil {
		return nil
	}
	return r.SaveBatch(ctx, tx, []*OutboxMessage{msg})
}

func (r *outboxRepository) SaveBatch(ctx context.Context, tx DBTX, msgs []*OutboxMessage) error {
	if len(msgs) == 0 {
		return nil
	}
	var fallback DBTX
	if r.pool != nil {
		fallback = r.pool
	}
	exec := ResolveExecutor(ctx, fallback, tx)
	if exec == nil {
		return errors.New("outbox: nil db executor")
	}

	for _, msg := range msgs {
		if msg.ID == uuid.Nil {
			msg.ID = uuid.New()
		}
		if msg.Status == "" {
			msg.Status = OutboxStatusPending
		}
		if msg.CreatedAt.IsZero() {
			msg.CreatedAt = time.Now().UTC()
		}
		if msg.RequestID == "" {
			msg.RequestID = logger.RequestIDFromContext(ctx)
		}
	}

	query := `
		INSERT INTO outbox_messages (
			id, service, topic, key, payload, status, retry_count, last_error, created_at, published_at, request_id
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, NULLIF($11, ''))`

	if bs, ok := exec.(batchSender); ok {
		batch := &pgx.Batch{}
		for _, msg := range msgs {
			batch.Queue(query,
				msg.ID, msg.Service, msg.Topic, msg.Key, msg.Payload,
				msg.Status, msg.RetryCount, msg.LastError, msg.CreatedAt, msg.PublishedAt, msg.RequestID,
			)
		}
		br := bs.SendBatch(ctx, batch)
		for i := 0; i < len(msgs); i++ {
			if _, err := br.Exec(); err != nil {
				_ = br.Close()
				return fmt.Errorf("outbox save batch: %w", err)
			}
		}
		if err := br.Close(); err != nil {
			return fmt.Errorf("close outbox save batch: %w", err)
		}
		return nil
	}

	for _, msg := range msgs {
		if _, err := exec.Exec(ctx, query,
			msg.ID, msg.Service, msg.Topic, msg.Key, msg.Payload,
			msg.Status, msg.RetryCount, msg.LastError, msg.CreatedAt, msg.PublishedAt, msg.RequestID,
		); err != nil {
			return fmt.Errorf("outbox save: %w", err)
		}
	}
	return nil
}

func (r *outboxRepository) PublishPending(ctx context.Context, service string, limit int, publish PublishFunc) (BatchResult, error) {
	var result BatchResult
	if r.pool == nil {
		return result, errors.New("outbox: nil pool")
	}

	items, err := r.claimPendingBatch(ctx, service, limit)
	if err != nil || len(items) == 0 {
		return result, err
	}

	// Publish outside the database transaction so external RPC/SMTP/Telegram I/O
	// never holds PostgreSQL row locks or pool connections.
	outcomes := publishInOrder(ctx, items, publish)
	result, err = r.recordBatchOutcomes(ctx, outcomes)
	return result, err
}

func (r *outboxRepository) claimPendingBatch(ctx context.Context, service string, limit int) ([]*OutboxMessage, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("claim outbox messages: begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	now := time.Now().UTC()
	leaseUntil := now.Add(outboxClaimLease)

	// A key whose head already failed contributes only that head, so it cannot starve other keys.
	selectQuery := `
		SELECT m.id, m.service, m.topic, m.key, m.payload, m.status, m.retry_count, m.last_error, m.created_at, m.published_at, COALESCE(m.request_id, '')
		FROM outbox_messages m
		WHERE m.service = $1 AND m.status = $2
		  AND (m.locked_until IS NULL OR m.locked_until <= $4)
		  AND NOT EXISTS (
			SELECT 1 FROM outbox_messages b
			WHERE b.service = m.service AND b.status = $2
			  AND b.topic = m.topic AND b.key = m.key
			  AND b.retry_count > 0
			  AND (b.created_at, b.id) < (m.created_at, m.id)
		  )
		ORDER BY m.created_at ASC, m.id ASC
		LIMIT $3
		FOR UPDATE OF m SKIP LOCKED`

	rows, err := tx.Query(ctx, selectQuery, service, OutboxStatusPending, limit, now)
	if err != nil {
		return nil, fmt.Errorf("claim outbox messages: query: %w", err)
	}

	var items []*OutboxMessage
	var ids []uuid.UUID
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
			&item.RequestID,
		); err != nil {
			rows.Close()
			return nil, fmt.Errorf("claim outbox messages: scan: %w", err)
		}
		items = append(items, &item)
		ids = append(ids, item.ID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("claim outbox messages: rows error: %w", err)
	}

	if len(ids) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE outbox_messages SET locked_until = $1 WHERE id = ANY($2)`, leaseUntil, ids); err != nil {
			return nil, fmt.Errorf("lease outbox messages: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit outbox claim tx: %w", err)
	}
	return items, nil
}

func (r *outboxRepository) recordBatchOutcomes(ctx context.Context, outcomes []publishOutcome) (BatchResult, error) {
	var result BatchResult
	// Detached short timeout guarantees published/failed outcomes still persist if shutdown started mid-publish.
	settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), outboxOutcomeTimeout)
	defer cancel()

	tx, err := r.pool.Begin(settleCtx)
	if err != nil {
		return result, fmt.Errorf("record outbox outcomes: begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback(settleCtx)
	}()

	now := time.Now().UTC()
	batch := &pgx.Batch{}

	for _, o := range outcomes {
		switch {
		case o.deferred:
			result.Deferred++
			batch.Queue(`
				UPDATE outbox_messages
				SET locked_until = NULL
				WHERE id = $1`,
				o.msg.ID,
			)
		case o.err == nil:
			result.Published++
			batch.Queue(`
				UPDATE outbox_messages
				SET status = $1, published_at = $2, last_error = NULL, locked_until = NULL
				WHERE id = $3`,
				OutboxStatusPublished, now, o.msg.ID,
			)
		default:
			result.Failed++
			var lockedUntil *time.Time
			var retryErr *RetryAfterError
			if errors.As(o.err, &retryErr) && retryErr.Delay > 0 {
				t := now.Add(retryErr.Delay)
				lockedUntil = &t
			}
			batch.Queue(`
				UPDATE outbox_messages
				SET retry_count = retry_count + 1, last_error = $1, locked_until = $2
				WHERE id = $3`,
				o.err.Error(), lockedUntil, o.msg.ID,
			)
		}
	}

	if batch.Len() > 0 {
		br := tx.SendBatch(settleCtx, batch)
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

	if err := tx.Commit(settleCtx); err != nil {
		return result, fmt.Errorf("commit outbox outcomes tx: %w", err)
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
		err := publish(logger.ContextWithRequestID(ctx, item.RequestID), item)
		if err != nil {
			blocked[blockKey] = struct{}{}
		}
		if errors.Is(err, ErrPublishDeferred) {
			outcomes = append(outcomes, publishOutcome{msg: item, deferred: true})
			continue
		}
		outcomes = append(outcomes, publishOutcome{msg: item, err: err})
	}
	return outcomes
}

func (r *outboxRepository) DeletePublished(ctx context.Context, service string, before time.Time, limit int) (int64, error) {
	if r.pool == nil {
		return 0, errors.New("outbox: nil pool")
	}
	// A message is never published before it is created, so created_at only lets ix_outbox_messages_fetch find the rows.
	tag, err := r.pool.Exec(ctx, `
		DELETE FROM outbox_messages WHERE id = ANY(ARRAY(
			SELECT id FROM outbox_messages
			WHERE service = $1 AND status = $2 AND created_at < $3 AND published_at < $3
			ORDER BY created_at
			LIMIT $4
			FOR UPDATE SKIP LOCKED
		))`, service, OutboxStatusPublished, before, limit)
	if err != nil {
		return 0, fmt.Errorf("delete published outbox messages: %w", err)
	}
	return tag.RowsAffected(), nil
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
