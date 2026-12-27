//go:build pgintegration

// Runs against a database migrated with migrations/000001_init.up.sql:
//
//	OUTBOX_PG_TEST_DSN=postgres://... go test -tags pgintegration ./database/
package database

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
)

func outboxPG(t *testing.T) (*pgxpool.Pool, string) {
	dsn := os.Getenv("OUTBOX_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("OUTBOX_PG_TEST_DSN not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool, "test-" + uuid.NewString()[:8]
}

func TestPG_PublishPending_PoisonedKeyDoesNotFillClaimWindow(t *testing.T) {
	pool, svc := outboxPG(t)
	ctx := context.Background()
	repo := NewOutboxRepository(pool)
	base := time.Now().UTC().Add(-time.Hour)

	var msgs []*OutboxMessage
	head := &OutboxMessage{Service: svc, Topic: "t", Key: "A", Payload: []byte("A0"), RetryCount: 3, CreatedAt: base}
	msgs = append(msgs, head)
	for i := 1; i <= 5; i++ {
		msgs = append(msgs, &OutboxMessage{Service: svc, Topic: "t", Key: "A", Payload: []byte{'A', byte('0' + i)}, CreatedAt: base.Add(time.Duration(i) * time.Second)})
	}
	msgs = append(msgs, &OutboxMessage{Service: svc, Topic: "t", Key: "B", Payload: []byte("B0"), CreatedAt: base.Add(time.Minute)})
	if err := repo.SaveBatch(ctx, nil, msgs); err != nil {
		t.Fatal(err)
	}

	var seen []string
	res, err := repo.PublishPending(ctx, svc, 3, func(_ context.Context, m *OutboxMessage) error {
		seen = append(seen, string(m.Payload))
		if m.Key == "A" {
			return errors.New("still failing")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 || seen[0] != "A0" || seen[1] != "B0" {
		t.Fatalf("claimed %v, want only the failing head A0 and B0", seen)
	}
	if res.Published != 1 || res.Failed != 1 {
		t.Fatalf("result %+v", res)
	}

	var retry int
	if err := pool.QueryRow(ctx, `SELECT retry_count FROM outbox_messages WHERE id = $1`, head.ID).Scan(&retry); err != nil || retry != 4 {
		t.Fatalf("head retry_count = %d err %v, want 4", retry, err)
	}

	// Once the head succeeds, its followers are claimed on the next cycle, in order.
	seen = nil
	for i := 0; i < 2; i++ {
		if _, err := repo.PublishPending(ctx, svc, 10, func(_ context.Context, m *OutboxMessage) error {
			seen = append(seen, string(m.Payload))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"A0", "A1", "A2", "A3", "A4", "A5"}
	if len(seen) != len(want) {
		t.Fatalf("drained %v, want %v", seen, want)
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("drained %v, want %v", seen, want)
		}
	}
}

func TestPG_PublishPending_FreshKeyFullyClaimed(t *testing.T) {
	pool, svc := outboxPG(t)
	ctx := context.Background()
	repo := NewOutboxRepository(pool)
	base := time.Now().UTC().Add(-time.Hour)
	var msgs []*OutboxMessage
	for i := 0; i < 4; i++ {
		msgs = append(msgs, &OutboxMessage{Service: svc, Topic: "t", Key: "A", Payload: []byte{byte('0' + i)}, CreatedAt: base.Add(time.Duration(i) * time.Second)})
	}
	if err := repo.SaveBatch(ctx, nil, msgs); err != nil {
		t.Fatal(err)
	}
	res, err := repo.PublishPending(ctx, svc, 10, func(context.Context, *OutboxMessage) error { return nil })
	if err != nil || res.Published != 4 {
		t.Fatalf("res %+v err %v, want all 4 published in one batch", res, err)
	}
}

func TestPG_DeletePublishedKeepsWhatIsStillNeeded(t *testing.T) {
	pool, svc := outboxPG(t)
	ctx := context.Background()
	repo := NewOutboxRepository(pool)
	old, recent := time.Now().Add(-8*24*time.Hour), time.Now().Add(-time.Hour)
	add := func(service, key, status string, created time.Time, published *time.Time) {
		t.Helper()
		if err := repo.Save(ctx, nil, &OutboxMessage{Service: service, Topic: "t", Key: key, Payload: []byte("{}"), Status: status, CreatedAt: created, PublishedAt: published}); err != nil {
			t.Fatal(err)
		}
	}
	for range 5 {
		add(svc, "old", OutboxStatusPublished, old, &old)
	}
	add(svc, "recent", OutboxStatusPublished, recent, &recent)
	add(svc, "published late", OutboxStatusPublished, old, &recent)
	add(svc, "pending", OutboxStatusPending, old, nil)
	add(svc+"-other", "other service", OutboxStatusPublished, old, &old)

	before := time.Now().Add(-7 * 24 * time.Hour)
	for _, want := range []int64{3, 2, 0} {
		if n, err := repo.DeletePublished(ctx, svc, before, 3); err != nil || n != want {
			t.Fatalf("deleted %d, %v; want %d", n, err, want)
		}
	}
	var left string
	if err := pool.QueryRow(ctx, `SELECT string_agg(key, ',' ORDER BY key) FROM outbox_messages WHERE service LIKE $1 || '%'`, svc).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != "other service,pending,published late,recent" {
		t.Fatalf("left %s", left)
	}
}

func TestPG_EventWaitsForASubscriber(t *testing.T) {
	pool, svc := outboxPG(t)
	ctx := context.Background()
	repo := NewOutboxRepository(pool)
	msg := &OutboxMessage{Service: svc, Topic: "t", Key: "k", Payload: []byte("{}")}
	if err := repo.Save(ctx, nil, msg); err != nil {
		t.Fatal(err)
	}
	status := func() (s string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT status FROM outbox_messages WHERE id = $1`, msg.ID).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	bus := messaging.NewMemoryBus().WithOptions(messaging.WithSyncDispatch(true))
	worker := NewOutboxWorker(svc, repo, bus, nil, nil, time.Millisecond)
	worker.ProcessOnce(ctx)
	if got := status(); got != OutboxStatusPending {
		t.Fatalf("status without a subscriber = %s, want PENDING", got)
	}

	delivered := 0
	if err := bus.Subscribe(ctx, "t", "g", func(context.Context, string, []byte) error { delivered++; return nil }); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond) // past the retry delay
	worker.ProcessOnce(ctx)
	if got := status(); got != OutboxStatusPublished || delivered != 1 {
		t.Fatalf("status = %s after %d deliveries, want PUBLISHED after 1", got, delivered)
	}
}

func TestPG_RequestIDReachesTheHandler(t *testing.T) {
	pool, svc := outboxPG(t)
	repo := NewOutboxRepository(pool)
	traced := logger.ContextWithRequestID(context.Background(), "req-1")
	base := time.Now().UTC().Add(-time.Hour)
	save := func(ctx context.Context, tx DBTX, key string, order int) {
		t.Helper()
		if err := repo.Save(ctx, tx, &OutboxMessage{Service: svc, Topic: "t", Key: key, Payload: []byte("{}"), CreatedAt: base.Add(time.Duration(order) * time.Second)}); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := pool.Begin(traced)
	if err != nil {
		t.Fatal(err)
	}
	save(traced, tx, "in-tx", 0)
	if err := tx.Commit(traced); err != nil {
		t.Fatal(err)
	}
	// Must not inherit the ID of the message before it.
	save(context.Background(), nil, "background", 1)
	save(traced, nil, "direct", 2)

	got := map[string]string{}
	bus := messaging.NewMemoryBus().WithOptions(messaging.WithSyncDispatch(true))
	if err := bus.Subscribe(context.Background(), "t", "g", func(ctx context.Context, key string, _ []byte) error {
		got[key] = logger.RequestIDFromContext(ctx)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	NewOutboxWorker(svc, repo, bus, nil, nil, time.Second).ProcessOnce(context.Background())
	if len(got) != 3 || got["in-tx"] != "req-1" || got["direct"] != "req-1" || got["background"] != "" {
		t.Fatalf("request IDs seen by the handler = %v", got)
	}
}
