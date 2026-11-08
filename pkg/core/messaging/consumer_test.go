package messaging

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/segmentio/kafka-go"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

type fakeReader struct {
	mu            sync.Mutex
	msgs          []kafka.Message
	committed     []int64
	fetchErr      error
	commitErr     error
	commitErrOnce bool
	cancel        context.CancelFunc
}

func (r *fakeReader) FetchMessage(ctx context.Context) (kafka.Message, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fetchErr != nil {
		err := r.fetchErr
		r.fetchErr = nil
		return kafka.Message{}, err
	}
	if len(r.msgs) == 0 {
		if r.cancel != nil {
			r.cancel()
		}
		return kafka.Message{}, ctx.Err()
	}
	m := r.msgs[0]
	r.msgs = r.msgs[1:]
	return m, nil
}

func (r *fakeReader) CommitMessages(ctx context.Context, msgs ...kafka.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.commitErr != nil {
		err := r.commitErr
		if r.commitErrOnce {
			r.commitErr = nil
		}
		return err
	}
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
	go func() {
		c.run(ctx)
		close(done)
	}()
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
	dlq := &fakeWriter{failures: 2}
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

func TestConsumer_FetchErrorRetries(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	log := logger.NewZapLogger(zap.New(core))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	r := &fakeReader{
		fetchErr: errors.New("network timeout"),
		msgs:     []kafka.Message{{Topic: "trades", Offset: 5, Key: []byte("k"), Value: []byte("v")}},
		cancel:   cancel,
	}
	c := &consumer{
		reader:  r,
		dlq:     &fakeWriter{},
		topic:   "trades",
		cfg:     DefaultSubscriberConfig(),
		handler: func(ctx context.Context, key string, payload []byte) error { return nil },
		logger:  log,
		sleep:   noSleep,
	}

	c.run(ctx)

	if logs.FilterMessage("messaging: fetch message failed, retrying").Len() != 1 {
		t.Fatalf("expected 1 fetch error log, got %d", logs.FilterMessage("messaging: fetch message failed, retrying").Len())
	}
	if len(r.committed) != 1 || r.committed[0] != 5 {
		t.Fatalf("expected offset 5 committed, got %v", r.committed)
	}
}

func TestConsumer_FetchErrorEOF(t *testing.T) {
	ctx := context.Background()
	r := &fakeReader{
		fetchErr: io.EOF,
	}
	c := &consumer{
		reader: r,
		sleep:  noSleep,
	}

	done := make(chan struct{})
	go func() {
		c.run(ctx)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("run should terminate on io.EOF")
	}
}

func TestConsumer_CommitRetry(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	log := logger.NewZapLogger(zap.New(core))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	r := &fakeReader{
		commitErr:     errors.New("commit timeout"),
		commitErrOnce: true,
		msgs:          []kafka.Message{{Topic: "trades", Offset: 10, Value: []byte("ok")}},
		cancel:        cancel,
	}

	c := &consumer{
		reader:  r,
		dlq:     &fakeWriter{},
		topic:   "trades",
		cfg:     DefaultSubscriberConfig(),
		handler: func(ctx context.Context, key string, payload []byte) error { return nil },
		logger:  log,
		sleep:   noSleep,
	}

	c.run(ctx)

	if logs.FilterMessage("messaging: commit message failed, retrying").Len() != 1 {
		t.Fatalf("expected 1 commit error log, got %d", logs.FilterMessage("messaging: commit message failed, retrying").Len())
	}
	if len(r.committed) != 1 || r.committed[0] != 10 {
		t.Fatalf("expected offset 10 committed after retry, got %v", r.committed)
	}
}

func TestConsumer_DeadLetterHeadersPreserved(t *testing.T) {
	m := kafka.Message{
		Topic:     "events",
		Partition: 3,
		Offset:    42,
		Key:       []byte("order-1"),
		Value:     []byte("data"),
		Headers: []kafka.Header{
			{Key: "source", Value: []byte("gateway")},
		},
	}

	c := &consumer{
		topic: "events",
		cfg:   DefaultSubscriberConfig(),
	}

	dlqMsg := c.buildDLQMessage(m, errors.New("parse error"))
	if dlqMsg.Topic != "events.dlq" {
		t.Errorf("expected topic events.dlq, got %s", dlqMsg.Topic)
	}

	headers := make(map[string]string)
	for _, h := range dlqMsg.Headers {
		headers[h.Key] = string(h.Value)
	}

	if headers["source"] != "gateway" {
		t.Errorf("expected source header 'gateway', got %s", headers["source"])
	}
	if headers["x-original-topic"] != "events" {
		t.Errorf("expected x-original-topic 'events', got %s", headers["x-original-topic"])
	}
	if headers["x-original-partition"] != "3" {
		t.Errorf("expected x-original-partition '3', got %s", headers["x-original-partition"])
	}
	if headers["x-original-offset"] != "42" {
		t.Errorf("expected x-original-offset '42', got %s", headers["x-original-offset"])
	}
	if headers["x-error"] != "parse error" {
		t.Errorf("expected x-error 'parse error', got %s", headers["x-error"])
	}
}

func TestConsumer_StandardLogFallback(t *testing.T) {
	// With logger = nil, ensure logging fallback paths execute without panic
	c := &consumer{
		topic: "test-topic",
		cfg:   DefaultSubscriberConfig(),
	}

	msg := kafka.Message{
		Topic:     "test-topic",
		Partition: 0,
		Offset:    1,
	}

	c.logFetchError(errors.New("fetch err"))
	c.logCommitError(msg, errors.New("commit err"))
	c.logHandlerError(msg, 1, errors.New("handler err"))
	c.logDeadLetterSuccess(msg, "test-topic.dlq")
	c.logDeadLetterError("test-topic.dlq", errors.New("dlq err"))
}

func TestSleepCtx(t *testing.T) {
	// Normal timer expiry
	if !sleepCtx(context.Background(), 5*time.Millisecond) {
		t.Error("expected sleepCtx to return true when timer expires")
	}

	// Cancelled context
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if sleepCtx(ctx, time.Second) {
		t.Error("expected sleepCtx to return false when context is cancelled")
	}
}

func TestConsumer_DeliverCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	c := &consumer{
		cfg: SubscriberConfig{
			InitialBackoff: 10 * time.Millisecond,
			MaxBackoff:     20 * time.Millisecond,
		},
		handler: func(ctx context.Context, key string, payload []byte) error {
			cancel()
			return errors.New("fail")
		},
		sleep: sleepCtx,
	}

	ok := c.deliver(ctx, kafka.Message{Topic: "t"})
	if ok {
		t.Fatal("expected deliver to return false when context is cancelled")
	}
}

func TestConsumer_DeadLetterWriteFailureLogged(t *testing.T) {
	core, logs := observer.New(zap.ErrorLevel)
	log := logger.NewZapLogger(zap.New(core))

	dlq := &fakeWriter{failures: 1}
	c := &consumer{
		dlq:   dlq,
		topic: "t",
		cfg: SubscriberConfig{
			MaxBackoff: time.Millisecond,
			DLQSuffix:  ".dlq",
		},
		logger: log,
		sleep:  noSleep,
	}

	ok := c.deadLetter(context.Background(), kafka.Message{Topic: "t"}, errors.New("cause"))
	if !ok {
		t.Fatal("expected deadLetter to succeed eventually")
	}
	if logs.FilterMessage("messaging: dead-letter write failed").Len() != 1 {
		t.Fatalf("expected 1 dead-letter write failed log, got %d", logs.FilterMessage("messaging: dead-letter write failed").Len())
	}
}

func TestConsumer_CommitCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := &fakeReader{
		commitErr: errors.New("commit failed"),
	}
	c := &consumer{
		reader: r,
		sleep: func(ctx context.Context, d time.Duration) bool {
			cancel()
			return false
		},
	}

	ok := c.commitWithRetry(ctx, kafka.Message{})
	if ok {
		t.Fatal("expected commitWithRetry to return false when context is cancelled")
	}
}
