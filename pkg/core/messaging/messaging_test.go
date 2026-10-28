package messaging

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/segmentio/kafka-go"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)
type fakeReader struct {
	mu        sync.Mutex
	msgs      []kafka.Message
	committed []int64
	cancel    context.CancelFunc
}

func (r *fakeReader) FetchMessage(ctx context.Context) (kafka.Message, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.msgs) == 0 {
		r.cancel()
		return kafka.Message{}, ctx.Err()
	}
	m := r.msgs[0]
	r.msgs = r.msgs[1:]
	return m, nil
}

func (r *fakeReader) CommitMessages(ctx context.Context, msgs ...kafka.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range msgs {
		r.committed = append(r.committed, m.Offset)
	}
	return nil
}

type fakeWriter struct {
	failures int
	written  []kafka.Message
}

func (w *fakeWriter) WriteMessages(ctx context.Context, msgs ...kafka.Message) error {
	if w.failures > 0 {
		w.failures--
		return errors.New("broker down")
	}
	w.written = append(w.written, msgs...)
	return nil
}

func noSleep(ctx context.Context, d time.Duration) bool { return ctx.Err() == nil }

func runConsumer(t *testing.T, msgs []kafka.Message, cfg SubscriberConfig, dlq *fakeWriter, h Handler) *fakeReader {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &fakeReader{msgs: msgs, cancel: cancel}
	c := &consumer{reader: r, dlq: dlq, topic: "trades", cfg: cfg, handler: h, logger: cfg.Logger, sleep: noSleep}

	done := make(chan struct{})
	go func() { c.run(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("consumer did not finish")
	}
	return r
}

func TestConsumer_RetriesFailingMessageBeforeMovingOn(t *testing.T) {
	var seen []int64
	calls := 0
	h := func(ctx context.Context, key string, payload []byte) error {
		calls++
		if string(payload) == "a" && calls < 3 {
			return errors.New("transient")
		}
		seen = append(seen, int64(payload[0]))
		return nil
	}
	cfg := SubscriberConfig{MaxAttempts: 5, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond, DLQSuffix: ".dlq"}
	r := runConsumer(t, []kafka.Message{
		{Topic: "trades", Offset: 1, Value: []byte("a")},
		{Topic: "trades", Offset: 2, Value: []byte("b")},
	}, cfg, &fakeWriter{}, h)

	if len(seen) != 2 || seen[0] != 'a' || seen[1] != 'b' {
		t.Fatalf("handled order = %v, want a then b", seen)
	}
	if len(r.committed) != 2 || r.committed[0] != 1 || r.committed[1] != 2 {
		t.Fatalf("committed = %v, want [1 2]", r.committed)
	}
}

func TestConsumer_DeadLettersAfterMaxAttempts(t *testing.T) {
	attempts := 0
	h := func(ctx context.Context, key string, payload []byte) error {
		attempts++
		return errors.New("permanent")
	}
	dlq := &fakeWriter{failures: 2} // DLQ itself is flaky; must still be retried
	cfg := SubscriberConfig{MaxAttempts: 3, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond, DLQSuffix: ".dlq"}
	r := runConsumer(t, []kafka.Message{{Topic: "trades", Offset: 9, Key: []byte("k"), Value: []byte("x")}}, cfg, dlq, h)

	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
	if len(dlq.written) != 1 || dlq.written[0].Topic != "trades.dlq" || string(dlq.written[0].Key) != "k" {
		t.Fatalf("dlq written = %+v", dlq.written)
	}
	if len(r.committed) != 1 || r.committed[0] != 9 {
		t.Fatalf("committed = %v, want [9] only after DLQ write", r.committed)
	}
}

func TestConsumer_PanicIsRetriedNotFatal(t *testing.T) {
	calls := 0
	h := func(ctx context.Context, key string, payload []byte) error {
		calls++
		if calls == 1 {
			panic("boom")
		}
		return nil
	}
	cfg := SubscriberConfig{MaxAttempts: 3, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond, DLQSuffix: ".dlq"}
	r := runConsumer(t, []kafka.Message{{Topic: "trades", Offset: 1, Value: []byte("x")}}, cfg, &fakeWriter{}, h)
	if calls != 2 || len(r.committed) != 1 {
		t.Fatalf("calls=%d committed=%v", calls, r.committed)
	}
}

func TestMemoryBus_HandlerOutlivesPublisherContext(t *testing.T) {
	bus := NewMemoryBus()
	got := make(chan error, 1)
	_ = bus.Subscribe(context.Background(), "t", "g", func(ctx context.Context, key string, payload []byte) error {
		time.Sleep(10 * time.Millisecond)
		got <- ctx.Err()
		return nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	_ = bus.Publish(ctx, "t", "k", []byte("v"))
	cancel() // e.g. the HTTP request finished

	select {
	case err := <-got:
		if err != nil {
			t.Fatalf("handler ctx cancelled with publisher: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("handler not called")
	}
}

func TestConsumer_LogsWithStructuredLogger(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	log := logger.NewZapLogger(zap.New(core))

	cfg := SubscriberConfig{
		MaxAttempts:    2,
		InitialBackoff: time.Millisecond,
		MaxBackoff:     time.Millisecond,
		DLQSuffix:      ".dlq",
		Logger:         log,
	}
	dlq := &fakeWriter{}
	msgs := []kafka.Message{{Topic: "trades", Key: []byte("k"), Value: []byte("bad")}}
	_ = runConsumer(t, msgs, cfg, dlq, func(ctx context.Context, key string, payload []byte) error {
		return errors.New("boom")
	})

	if logs.FilterMessage("messaging: handler failed").Len() != 2 {
		t.Fatalf("expected 2 handler failed logs, got %d", logs.FilterMessage("messaging: handler failed").Len())
	}
	if logs.FilterMessage("messaging: message dead-lettered").Len() != 1 {
		t.Fatalf("expected 1 dead-letter log, got %d", logs.FilterMessage("messaging: message dead-lettered").Len())
	}
}

func TestMemoryBus_WithLogger(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	log := logger.NewZapLogger(zap.New(core))
	bus := NewMemoryBus(log)

	done := make(chan struct{})
	_ = bus.Subscribe(context.Background(), "t", "g", func(ctx context.Context, key string, payload []byte) error {
		defer close(done)
		return errors.New("handler failed")
	})
	_ = bus.Publish(context.Background(), "t", "k", []byte("v"))
	<-done
	time.Sleep(10 * time.Millisecond)
	if logs.FilterMessage("messaging: memory bus handler failed").Len() != 1 {
		t.Fatal("expected 1 memory bus handler failure logged")
	}
}
