package database

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
)

func TestPublishInOrder_DeferredSentinelBlocksKeyWithoutAttempt(t *testing.T) {
	items := []*OutboxMessage{
		{Topic: "w", Key: "A", Payload: []byte("1")},
		{Topic: "w", Key: "A", Payload: []byte("2")},
		{Topic: "w", Key: "B", Payload: []byte("3")},
	}
	var published []string
	out := publishInOrder(context.Background(), items, func(_ context.Context, m *OutboxMessage) error {
		if string(m.Payload) == "1" {
			return ErrPublishDeferred
		}
		published = append(published, string(m.Payload))
		return nil
	})
	if len(published) != 1 || published[0] != "3" {
		t.Fatalf("published = %v, want [3]", published)
	}
	if !out[0].deferred || out[0].err != nil || !out[1].deferred || out[2].deferred || out[2].err != nil {
		t.Fatalf("unexpected outcomes: %+v", out)
	}
}

// fakeOutboxRepo replays a fixed set of pending messages through publishInOrder.
type fakeOutboxRepo struct {
	OutboxRepository
	pending []*OutboxMessage
	last    BatchResult
}

func (r *fakeOutboxRepo) PublishPending(ctx context.Context, _ string, _ int, publish PublishFunc) (BatchResult, error) {
	var res BatchResult
	var still []*OutboxMessage
	for _, o := range publishInOrder(ctx, r.pending, publish) {
		switch {
		case o.deferred:
			res.Deferred++
			still = append(still, o.msg)
		case o.err == nil:
			res.Published++
		default:
			res.Failed++
			o.msg.RetryCount++
			still = append(still, o.msg)
		}
	}
	r.pending = still
	r.last = res
	return res, nil
}

type flakyPublisher struct {
	fail  map[string]bool
	calls map[string]int
}

func (p *flakyPublisher) Publish(_ context.Context, _ string, _ string, payload []byte) error {
	p.calls[string(payload)]++
	if p.fail[string(payload)] {
		return errors.New("handler failed")
	}
	return nil
}

func (p *flakyPublisher) Close() error { return nil }

func TestOutboxWorker_BackoffSpacesRetriesOfFailingMessage(t *testing.T) {
	poisoned := &OutboxMessage{ID: uuid.New(), Topic: "t", Key: "A", Payload: []byte("bad")}
	repo := &fakeOutboxRepo{pending: []*OutboxMessage{poisoned}}
	pub := &flakyPublisher{fail: map[string]bool{"bad": true}, calls: map[string]int{}}
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	w := NewOutboxWorker("svc", repo, pub, nil, nil, time.Second).WithBackoff(time.Second, 8*time.Second)
	w.now = func() time.Time { return clock }

	w.ProcessOnce(context.Background()) // attempt 1 fails, next retry in 1s
	w.ProcessOnce(context.Background()) // still inside backoff: deferred
	if pub.calls["bad"] != 1 || repo.last.Deferred != 1 {
		t.Fatalf("calls=%d last=%+v, want 1 call and a deferred retry", pub.calls["bad"], repo.last)
	}
	if poisoned.RetryCount != 1 {
		t.Fatalf("a deferred cycle must not count an attempt, retry_count=%d", poisoned.RetryCount)
	}

	clock = clock.Add(time.Second)
	w.ProcessOnce(context.Background()) // attempt 2 fails, next retry in 2s
	clock = clock.Add(time.Second)
	w.ProcessOnce(context.Background()) // 1s later: deferred
	if pub.calls["bad"] != 2 {
		t.Fatalf("calls=%d, want 2 (second delay is 2s)", pub.calls["bad"])
	}

	pub.fail["bad"] = false
	clock = clock.Add(time.Second)
	w.ProcessOnce(context.Background())
	if pub.calls["bad"] != 3 || len(repo.pending) != 0 {
		t.Fatalf("calls=%d pending=%d, want success on the third attempt", pub.calls["bad"], len(repo.pending))
	}
	if len(w.retryAt) != 0 {
		t.Fatal("backoff entry must be cleared after success")
	}
}

func TestOutboxWorker_PoisonedKeyDoesNotBlockOtherKeys(t *testing.T) {
	var pending []*OutboxMessage
	pending = append(pending, &OutboxMessage{ID: uuid.New(), Topic: "t", Key: "A", Payload: []byte("bad")})
	for i := 0; i < 3; i++ {
		pending = append(pending, &OutboxMessage{ID: uuid.New(), Topic: "t", Key: "A", Payload: []byte{'a', byte('0' + i)}})
	}
	pending = append(pending, &OutboxMessage{ID: uuid.New(), Topic: "t", Key: "B", Payload: []byte("b")})
	repo := &fakeOutboxRepo{pending: pending}
	pub := &flakyPublisher{fail: map[string]bool{"bad": true}, calls: map[string]int{}}

	w := NewOutboxWorker("svc", repo, pub, nil, nil, time.Second)
	w.ProcessOnce(context.Background())
	if pub.calls["b"] != 1 {
		t.Fatal("other keys must still be published")
	}
	for i := 0; i < 3; i++ {
		if pub.calls[string([]byte{'a', byte('0' + i)})] != 0 {
			t.Fatal("later messages of the failing key must wait (ordering)")
		}
	}
	if len(repo.pending) != 4 {
		t.Fatalf("pending = %d, want the poisoned head plus its 3 followers", len(repo.pending))
	}
}

func TestOutboxWorker_BackoffDelayCaps(t *testing.T) {
	w := NewOutboxWorker("svc", nil, nil, nil, nil, time.Second).WithBackoff(time.Second, 10*time.Second)
	for attempt, want := range map[int]time.Duration{1: time.Second, 2: 2 * time.Second, 3: 4 * time.Second, 4: 8 * time.Second, 5: 10 * time.Second, 1000: 10 * time.Second} {
		if got := w.backoffDelay(attempt); got != want {
			t.Errorf("backoffDelay(%d) = %s, want %s", attempt, got, want)
		}
	}
}

func TestOutboxWorker_PruneBackoffDropsStaleEntries(t *testing.T) {
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	w := NewOutboxWorker("svc", nil, nil, nil, nil, time.Second).WithBackoff(time.Second, time.Minute)
	w.now = func() time.Time { return clock }
	stale, fresh := uuid.New(), uuid.New()
	w.retryAt[stale] = clock.Add(-2 * time.Minute)
	w.retryAt[fresh] = clock.Add(time.Second)
	w.pruneBackoff()
	if _, ok := w.retryAt[stale]; ok {
		t.Fatal("stale entry must be pruned")
	}
	if _, ok := w.retryAt[fresh]; !ok {
		t.Fatal("active entry must be kept")
	}
}

func TestOutboxWorker_PublishWithBackoffReturnsRetryAfterError(t *testing.T) {
	pub := &flakyPublisher{fail: map[string]bool{"bad": true}, calls: map[string]int{}}
	w := NewOutboxWorker("svc", nil, pub, nil, nil, time.Second).WithBackoff(time.Second, 8*time.Second)
	msg := &OutboxMessage{ID: uuid.New(), Topic: "t", Key: "A", Payload: []byte("bad"), RetryCount: 2}

	err := w.publishWithBackoff(context.Background(), msg)
	var retryErr *RetryAfterError
	if !errors.As(err, &retryErr) {
		t.Fatalf("expected *RetryAfterError, got %T (%v)", err, err)
	}
	if retryErr.Delay != 4*time.Second {
		t.Fatalf("delay = %s, want 4s for attempt 3", retryErr.Delay)
	}
	if retryErr.Error() != "handler failed" {
		t.Fatalf("error = %q, want %q", retryErr.Error(), "handler failed")
	}
}

type erringPublisher struct{ err error }

func (p erringPublisher) Publish(context.Context, string, string, []byte) error { return p.err }

func (p erringPublisher) Close() error { return nil }

func TestOutboxWorker_KeepsTheDelayTheHandlerAskedFor(t *testing.T) {
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		asked, want time.Duration
	}{"asked": {15 * time.Second, 15 * time.Second}, "no delay asked": {0, 4 * time.Second}} {
		// The memory bus joins the errors of its handlers.
		inner := errors.Join(&RetryAfterError{Err: errors.New("rpc down"), Delay: tc.asked})
		w := NewOutboxWorker("svc", nil, erringPublisher{inner}, nil, nil, time.Second).WithBackoff(time.Second, 8*time.Second)
		w.now = func() time.Time { return clock }
		msg := &OutboxMessage{ID: uuid.New(), RetryCount: 2}
		var got *RetryAfterError
		if err := w.publishWithBackoff(context.Background(), msg); !errors.As(err, &got) || got.Delay != tc.want {
			t.Errorf("%s: %+v, want a delay of %s", name, got, tc.want)
		}
		if next := w.retryAt[msg.ID]; !next.Equal(clock.Add(tc.want)) {
			t.Errorf("%s: next try at %s", name, next)
		}
	}
}

// batchOutboxRepo claims at most limit messages per call, like the real one.
type batchOutboxRepo struct {
	OutboxRepository
	pending int
	fail    bool
	claims  int
	onClaim func()
}

func (r *batchOutboxRepo) PublishPending(_ context.Context, _ string, limit int, _ PublishFunc) (BatchResult, error) {
	r.claims++
	if r.onClaim != nil {
		r.onClaim()
	}
	n := min(limit, r.pending)
	if r.fail {
		return BatchResult{Failed: n}, nil
	}
	r.pending -= n
	return BatchResult{Published: n}, nil
}

func TestOutboxWorker_DrainsTheBacklogInOneTick(t *testing.T) {
	for name, tc := range map[string]struct {
		repo          *batchOutboxRepo
		stop          bool
		claims, still int
	}{
		"several batches":         {&batchOutboxRepo{pending: 120}, false, 3, 0},
		"exactly full batches":    {&batchOutboxRepo{pending: 100}, false, 3, 0},
		"less than a batch":       {&batchOutboxRepo{pending: 7}, false, 1, 0},
		"only failures":           {&batchOutboxRepo{pending: 120, fail: true}, false, 1, 120},
		"stopped during a batch":  {&batchOutboxRepo{pending: 120}, true, 1, 70},
		"nothing waits to be run": {&batchOutboxRepo{}, false, 1, 0},
	} {
		t.Run(name, func(t *testing.T) {
			w := NewOutboxWorker("svc", tc.repo, &flakyPublisher{}, nil, nil, time.Second)
			if tc.stop {
				tc.repo.onClaim = w.Stop
			}
			w.drain(context.Background())
			if tc.repo.claims != tc.claims || tc.repo.pending != tc.still {
				t.Fatalf("%d claims, %d left; want %d and %d", tc.repo.claims, tc.repo.pending, tc.claims, tc.still)
			}
		})
	}
}

// stuckOutboxRepo never finishes a batch while its backlog keeps ageing.
type stuckOutboxRepo struct {
	OutboxRepository
	release chan struct{}
	age     atomic.Int64
	fail    atomic.Bool
}

func (r *stuckOutboxRepo) PublishPending(context.Context, string, int, PublishFunc) (BatchResult, error) {
	<-r.release
	return BatchResult{}, nil
}

func (r *stuckOutboxRepo) GetOutboxStats(context.Context, string) (int64, int64, error) {
	if r.fail.Load() {
		return 0, 0, errors.New("db down")
	}
	return 1, r.age.Add(400), nil
}

func (r *stuckOutboxRepo) DeletePublished(context.Context, string, time.Time, int) (int64, error) {
	return 0, nil
}

func TestOutboxWorker_BacklogIsMeasuredWhilePublishingIsStuck(t *testing.T) {
	metrics := telemetry.NewMetrics("outbox_test")
	gauge := func(name string) float64 {
		families, err := metrics.Registry().Gather()
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range families {
			if f.GetName() == name {
				return f.GetMetric()[0].GetGauge().GetValue()
			}
		}
		return 0
	}
	repo := &stuckOutboxRepo{release: make(chan struct{})}
	w := NewOutboxWorker("svc", repo, &flakyPublisher{}, metrics, nil, time.Millisecond)
	w.statsInterval = time.Millisecond
	w.Start(context.Background())
	deadline := time.Now().Add(5 * time.Second)
	for gauge("outbox_oldest_pending_age_seconds") < 2000 {
		if time.Now().After(deadline) {
			t.Fatal("the backlog age stopped growing while a publish was stuck")
		}
		time.Sleep(time.Millisecond)
	}
	close(repo.release)
	w.Stop()

	const lastSuccess = "outbox_stats_last_success_timestamp_seconds"
	metrics.SetRawGauge(lastSuccess+`{service="svc"}`, "", 1)
	repo.fail.Store(true)
	w.updateStats(context.Background())
	if got := gauge(lastSuccess); got != 1 {
		t.Fatalf("last success = %v after a failed read, want it unchanged", got)
	}
}
