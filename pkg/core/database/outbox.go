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
)

const (
	OutboxStatusPending   = "PENDING"
	OutboxStatusPublished = "PUBLISHED"
	// OutboxStatusFailed is legacy: messages are no longer parked, a failed publish stays PENDING
	// and is retried until it succeeds (outbox_oldest_pending_age_seconds alerts on a stuck one).
	OutboxStatusFailed = "FAILED"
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

// PublishFunc publishes a single outbox message.
type PublishFunc func(ctx context.Context, msg *OutboxMessage) error

// ErrPublishDeferred skips a message this cycle without counting an attempt; its key stays blocked.
var ErrPublishDeferred = errors.New("outbox: publish deferred")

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
	}

	query := `
		INSERT INTO outbox_messages (
			id, service, topic, key, payload, status, retry_count, last_error, created_at, published_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`

	if bs, ok := exec.(batchSender); ok {
		batch := &pgx.Batch{}
		for _, msg := range msgs {
			batch.Queue(query,
				msg.ID, msg.Service, msg.Topic, msg.Key, msg.Payload,
				msg.Status, msg.RetryCount, msg.LastError, msg.CreatedAt, msg.PublishedAt,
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
			msg.Status, msg.RetryCount, msg.LastError, msg.CreatedAt, msg.PublishedAt,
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

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return result, fmt.Errorf("claim outbox messages: begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	// A key whose head already failed contributes only that head, so it cannot starve other keys.
	selectQuery := `
		SELECT m.id, m.service, m.topic, m.key, m.payload, m.status, m.retry_count, m.last_error, m.created_at, m.published_at
		FROM outbox_messages m
		WHERE m.service = $1 AND m.status = $2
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
			batch.Queue(`
				UPDATE outbox_messages
				SET retry_count = retry_count + 1, last_error = $1
				WHERE id = $2`,
				o.err.Error(), o.msg.ID,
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
		if errors.Is(err, ErrPublishDeferred) {
			outcomes = append(outcomes, publishOutcome{msg: item, deferred: true})
			continue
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
