package worker_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/template"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/worker"
)

// ============================================================================
// Test Doubles & Fixtures
// ============================================================================

// MockSubscriber implements messaging.Subscriber with synchronous Deliver control.
type MockSubscriber struct {
	mu      sync.Mutex
	topic   string
	groupID string
	handler messaging.Handler
	closed  bool
}

func NewMockSubscriber() *MockSubscriber {
	return &MockSubscriber{}
}

func (m *MockSubscriber) Subscribe(ctx context.Context, topic string, groupID string, handler messaging.Handler) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return messaging.ErrSubscriberClosed
	}
	m.topic = topic
	m.groupID = groupID
	m.handler = handler
	return nil
}

func (m *MockSubscriber) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return nil
}

func (m *MockSubscriber) Deliver(ctx context.Context, key string, payload []byte) error {
	m.mu.Lock()
	handler := m.handler
	closed := m.closed
	m.mu.Unlock()

	if closed {
		return messaging.ErrSubscriberClosed
	}
	if handler == nil {
		return errors.New("handler not registered")
	}
	return handler(ctx, key, payload)
}

// MockNotificationService records processed events and supports latency & error injection.
type MockNotificationService struct {
	mu                 sync.Mutex
	events             []*contracts.NotificationEvent
	currentConcurrency atomic.Int32
	maxConcurrency     atomic.Int32
	processFn          func(ctx context.Context, event *contracts.NotificationEvent) error
}

func NewMockNotificationService() *MockNotificationService {
	return &MockNotificationService{
		events: make([]*contracts.NotificationEvent, 0),
	}
}

func (m *MockNotificationService) ProcessNotification(ctx context.Context, event *contracts.NotificationEvent) error {
	cur := m.currentConcurrency.Add(1)
	defer m.currentConcurrency.Add(-1)

	// Update peak concurrency observed
	for {
		max := m.maxConcurrency.Load()
		if cur <= max || m.maxConcurrency.CompareAndSwap(max, cur) {
			break
		}
	}

	m.mu.Lock()
	m.events = append(m.events, event)
	fn := m.processFn
	m.mu.Unlock()

	if fn != nil {
		return fn(ctx, event)
	}
	return nil
}

func (m *MockNotificationService) SendCustomEmail(ctx context.Context, recipient, subject, htmlBody, textBody string) error {
	return nil
}

func (m *MockNotificationService) RenderPreview(templateID contracts.TemplateID, data map[string]interface{}) (*template.RenderedEmail, error) {
	return nil, nil
}

func (m *MockNotificationService) GetCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.events)
}

func (m *MockNotificationService) GetEvents() []*contracts.NotificationEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := make([]*contracts.NotificationEvent, len(m.events))
	copy(cp, m.events)
	return cp
}

func makeTestEvent(id string) ([]byte, *contracts.NotificationEvent) {
	event := &contracts.NotificationEvent{
		ID:        id,
		Channel:   contracts.ChannelEmail,
		Template:  contracts.TemplateWalletOtp,
		Recipient: "trader@example.com",
		Data: map[string]interface{}{
			"otp_code": "859124",
		},
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	payload, _ := json.Marshal(event)
	return payload, event
}

// ============================================================================
// 1. Constructor & Defaults Verification
// ============================================================================

func TestNotificationWorker_ConstructorDefaults(t *testing.T) {
	w := worker.NewNotificationWorker(nil, nil, "topic", "group", 0, 0, nil)
	assert.Equal(t, worker.DefaultWorkerCount, w.WorkerCount(), "expected fallback to DefaultWorkerCount (5)")
	assert.Equal(t, worker.DefaultQueueSize, w.QueueSize(), "expected fallback to DefaultQueueSize (100)")
}

func TestNotificationWorker_NegativeParametersFallback(t *testing.T) {
	log := logger.NewNopLogger()
	w := worker.NewNotificationWorker(nil, nil, "topic", "group", -5, -20, log)
	assert.Equal(t, worker.DefaultWorkerCount, w.WorkerCount())
	assert.Equal(t, worker.DefaultQueueSize, w.QueueSize())
}

// ============================================================================
// 2. Bounded Concurrency Test (Requirement 1)
// ============================================================================

func TestNotificationWorker_BoundedConcurrency(t *testing.T) {
	const (
		workerCount = 3
		queueSize   = 50
		totalEvents = 30
	)

	sub := NewMockSubscriber()
	mockSvc := NewMockNotificationService()
	log := logger.NewNopLogger()

	var (
		completedCount int32
		wgCompleted    sync.WaitGroup
	)

	wgCompleted.Add(totalEvents)

	mockSvc.processFn = func(ctx context.Context, event *contracts.NotificationEvent) error {
		// Hold worker for 25ms to induce concurrent overlapping execution
		time.Sleep(25 * time.Millisecond)
		atomic.AddInt32(&completedCount, 1)
		wgCompleted.Done()
		return nil
	}

	w := worker.NewNotificationWorker(sub, mockSvc, "notification-events", "notif-group", workerCount, queueSize, log)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	err := w.Start(ctx)
	require.NoError(t, err)

	// Deliver all 30 events rapidly
	for i := 1; i <= totalEvents; i++ {
		payload, _ := makeTestEvent(fmt.Sprintf("evt-concurrency-%03d", i))
		err := sub.Deliver(ctx, fmt.Sprintf("key-%d", i), payload)
		require.NoError(t, err, "delivering event %d must succeed", i)
	}

	// Wait for all 30 events to finish processing
	done := make(chan struct{})
	go func() {
		wgCompleted.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for events to finish processing")
	}

	w.Stop()

	peak := mockSvc.maxConcurrency.Load()
	completed := atomic.LoadInt32(&completedCount)

	assert.Equal(t, int32(totalEvents), completed, "expected all events to be processed")
	assert.LessOrEqual(t, int(peak), workerCount, "peak concurrency (%d) must not exceed workerCount (%d)", peak, workerCount)
	assert.Greater(t, int(peak), 1, "expected concurrent processing across workers, got peak: %d", peak)
}

// ============================================================================
// 3. Queue Buffering & Backpressure Tests (Requirement 2)
// ============================================================================

func TestNotificationWorker_QueueBufferingAndBackpressure_ContextCancel(t *testing.T) {
	const (
		workerCount = 1
		queueSize   = 3
	)

	sub := NewMockSubscriber()
	mockSvc := NewMockNotificationService()
	log := logger.NewNopLogger()

	workerBlock := make(chan struct{})
	workerStarted := make(chan struct{}, 1)

	mockSvc.processFn = func(ctx context.Context, event *contracts.NotificationEvent) error {
		select {
		case workerStarted <- struct{}{}:
		default:
		}
		// Block the single worker until released
		<-workerBlock
		return nil
	}

	w := worker.NewNotificationWorker(sub, mockSvc, "notification-events", "notif-group", workerCount, queueSize, log)
	ctx := context.Background()
	err := w.Start(ctx)
	require.NoError(t, err)

	// 1. Deliver Event 1: Picked up by the 1 worker, which blocks on workerBlock
	payload1, _ := makeTestEvent("evt-bp-001")
	err = sub.Deliver(ctx, "key-1", payload1)
	require.NoError(t, err)

	// Wait for worker to enter ProcessNotification
	select {
	case <-workerStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not start processing event 1")
	}

	// 2. Deliver Events 2, 3, 4: Saturated the buffer (capacity 3)
	for i := 2; i <= 4; i++ {
		payload, _ := makeTestEvent(fmt.Sprintf("evt-bp-%03d", i))
		err = sub.Deliver(ctx, fmt.Sprintf("key-%d", i), payload)
		require.NoError(t, err, "buffering event %d should succeed without blocking", i)
	}

	// 3. Queue is now 100% full (1 in-flight + 3 in buffer = 4).
	// Attempting to deliver Event 5 with a 50ms context timeout must block and return DeadlineExceeded.
	payload5, _ := makeTestEvent("evt-bp-005")
	ctxTimeout, cancelTimeout := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancelTimeout()

	err = sub.Deliver(ctxTimeout, "key-5", payload5)
	require.Error(t, err, "delivering to full queue with expired context must return error")
	assert.True(t, errors.Is(err, context.DeadlineExceeded), "expected context.DeadlineExceeded, got: %v", err)

	// 4. Release worker and cleanly stop
	close(workerBlock)
	w.Stop()
}

func TestNotificationWorker_QueueBufferingAndBackpressure_ReleaseWhenQueueFrees(t *testing.T) {
	const (
		workerCount = 1
		queueSize   = 2
	)

	sub := NewMockSubscriber()
	mockSvc := NewMockNotificationService()
	log := logger.NewNopLogger()

	workerBlock := make(chan struct{})
	workerStarted := make(chan struct{}, 1)

	mockSvc.processFn = func(ctx context.Context, event *contracts.NotificationEvent) error {
		select {
		case workerStarted <- struct{}{}:
		default:
		}
		<-workerBlock
		return nil
	}

	w := worker.NewNotificationWorker(sub, mockSvc, "notification-events", "notif-group", workerCount, queueSize, log)
	ctx := context.Background()
	err := w.Start(ctx)
	require.NoError(t, err)

	// Deliver Event 1 (in-flight on worker 1)
	payload1, _ := makeTestEvent("evt-release-001")
	err = sub.Deliver(ctx, "key-1", payload1)
	require.NoError(t, err)

	<-workerStarted

	// Deliver Events 2 and 3 (fills the buffer: 2 items)
	for i := 2; i <= 3; i++ {
		payload, _ := makeTestEvent(fmt.Sprintf("evt-release-%03d", i))
		err = sub.Deliver(ctx, fmt.Sprintf("key-%d", i), payload)
		require.NoError(t, err)
	}

	// Deliver Event 4 in background: must block initially
	payload4, _ := makeTestEvent("evt-release-004")
	deliverErrCh := make(chan error, 1)

	go func() {
		deliverErrCh <- sub.Deliver(context.Background(), "key-4", payload4)
	}()

	// Verify Event 4 does NOT succeed immediately (blocked by backpressure)
	select {
	case err := <-deliverErrCh:
		t.Fatalf("expected Event 4 to block on full queue, but it returned: %v", err)
	case <-time.After(50 * time.Millisecond):
		// Expected: still blocked
	}

	// Unblock worker to consume jobs and free buffer space
	close(workerBlock)

	// Event 4 should now unblock and succeed
	select {
	case err := <-deliverErrCh:
		require.NoError(t, err, "Event 4 should succeed once buffer space is freed")
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Event 4 to unblock")
	}

	w.Stop()
}

// ============================================================================
// 4. Graceful Shutdown Drain Tests (Requirement 3: 50+ messages, zero loss)
// ============================================================================

func TestNotificationWorker_GracefulShutdown_DrainBufferedJobs(t *testing.T) {
	const (
		workerCount = 4
		queueSize   = 100
		totalJobs   = 60 // 50+ messages requirement
	)

	sub := NewMockSubscriber()
	mockSvc := NewMockNotificationService()
	log := logger.NewNopLogger()

	var mu sync.Mutex
	processedIDs := make(map[string]bool)

	mockSvc.processFn = func(ctx context.Context, event *contracts.NotificationEvent) error {
		// Simulate small processing latency so queued jobs accumulate
		time.Sleep(5 * time.Millisecond)
		mu.Lock()
		processedIDs[event.ID] = true
		mu.Unlock()
		return nil
	}

	w := worker.NewNotificationWorker(sub, mockSvc, "notification-events", "notif-group", workerCount, queueSize, log)
	ctx := context.Background()
	err := w.Start(ctx)
	require.NoError(t, err)

	// Rapidly enqueue all 60 messages
	for i := 1; i <= totalJobs; i++ {
		id := fmt.Sprintf("drain-evt-%03d", i)
		payload, _ := makeTestEvent(id)
		err := sub.Deliver(ctx, fmt.Sprintf("key-%d", i), payload)
		require.NoError(t, err, "enqueueing job %d must succeed", i)
	}

	// Immediately trigger shutdown while jobs are in-flight and queued
	shutdownStarted := time.Now()
	w.Stop()
	drainDuration := time.Since(shutdownStarted)

	t.Logf("Graceful shutdown drain completed in %v for %d jobs", drainDuration, totalJobs)

	// Verify 100% of messages are processed to completion without data loss
	mu.Lock()
	defer mu.Unlock()

	assert.Equal(t, totalJobs, len(processedIDs), "all 60 queued jobs must be processed during graceful drain")

	for i := 1; i <= totalJobs; i++ {
		id := fmt.Sprintf("drain-evt-%03d", i)
		assert.True(t, processedIDs[id], "job %s was lost or not processed during drain", id)
	}

	assert.Equal(t, 0, w.QueueLen(), "queue length must be 0 after graceful drain")
}

func TestNotificationWorker_GracefulShutdown_RejectAfterStop(t *testing.T) {
	sub := NewMockSubscriber()
	mockSvc := NewMockNotificationService()
	log := logger.NewNopLogger()

	w := worker.NewNotificationWorker(sub, mockSvc, "notification-events", "notif-group", 1, 10, log)
	err := w.Start(context.Background())
	require.NoError(t, err)

	// Stop worker
	w.Stop()

	// Attempt to deliver an event after Stop() has returned
	payload, _ := makeTestEvent("evt-after-stop")
	err = sub.Deliver(context.Background(), "key-after-stop", payload)

	// Must be rejected with ErrWorkerStopped or ErrSubscriberClosed
	require.Error(t, err, "delivering after Stop must be rejected")
	assert.True(t, errors.Is(err, worker.ErrWorkerStopped) || errors.Is(err, messaging.ErrSubscriberClosed),
		"expected ErrWorkerStopped or ErrSubscriberClosed, got: %v", err)
	assert.Equal(t, 0, mockSvc.GetCount(), "no events should be processed after stop")
}

// ============================================================================
// 5. Poison Pill / Malformed JSON Handling (Requirement 4)
// ============================================================================

func TestNotificationWorker_PoisonPill_MalformedJSON(t *testing.T) {
	sub := NewMockSubscriber()
	mockSvc := NewMockNotificationService()
	log := logger.NewNopLogger()

	w := worker.NewNotificationWorker(sub, mockSvc, "notification-events", "notif-group", 1, 10, log)
	err := w.Start(context.Background())
	require.NoError(t, err)
	defer w.Stop()

	ctx := context.Background()

	// 1. Deliver sequence of malformed payloads (poison pills)
	poisonPills := [][]byte{
		[]byte("{invalid json structure"),
		[]byte(""),
		[]byte("not json at all"),
		[]byte("{\"id\": \"unclosed string"),
		[]byte("12345"),
		[]byte("[1, 2, 3]"),
	}

	for idx, pill := range poisonPills {
		err := sub.Deliver(ctx, fmt.Sprintf("poison-%d", idx), pill)
		// Malformed payloads return nil to allow broker to commit past them without stalling partition
		assert.NoError(t, err, "poison pill %d must not cause subscriber handler to return error", idx)
	}

	// 2. Mock service should have received zero events
	assert.Equal(t, 0, mockSvc.GetCount(), "mock service must not receive malformed events")

	// 3. Deliver a valid event to prove worker is healthy and fully operational
	validPayload, _ := makeTestEvent("evt-valid-after-poison")
	err = sub.Deliver(ctx, "valid-key", validPayload)
	require.NoError(t, err)

	// Wait briefly for valid event to be processed
	require.Eventually(t, func() bool {
		return mockSvc.GetCount() == 1
	}, 2*time.Second, 10*time.Millisecond, "worker must process valid event after poison pills")

	events := mockSvc.GetEvents()
	require.Len(t, events, 1)
	assert.Equal(t, "evt-valid-after-poison", events[0].ID)
}

// ============================================================================
// 6. Service Error Resilience & Panic Recovery
// ============================================================================

func TestNotificationWorker_ServiceError_Resilience(t *testing.T) {
	sub := NewMockSubscriber()
	mockSvc := NewMockNotificationService()
	log := logger.NewNopLogger()

	var processedCount int32

	mockSvc.processFn = func(ctx context.Context, event *contracts.NotificationEvent) error {
		atomic.AddInt32(&processedCount, 1)
		if event.ID == "evt-fail" {
			return errors.New("simulated transient provider outage")
		}
		return nil
	}

	w := worker.NewNotificationWorker(sub, mockSvc, "notification-events", "notif-group", 1, 10, log)
	err := w.Start(context.Background())
	require.NoError(t, err)
	defer w.Stop()

	ctx := context.Background()

	// Deliver failing event
	failPayload, _ := makeTestEvent("evt-fail")
	err = sub.Deliver(ctx, "fail-key", failPayload)
	require.NoError(t, err)

	// Deliver succeeding event
	okPayload, _ := makeTestEvent("evt-ok")
	err = sub.Deliver(ctx, "ok-key", okPayload)
	require.NoError(t, err)

	// Both events must be attempted
	require.Eventually(t, func() bool {
		return atomic.LoadInt32(&processedCount) == 2
	}, 2*time.Second, 10*time.Millisecond, "both events must be processed")

	events := mockSvc.GetEvents()
	require.Len(t, events, 2)
	assert.Equal(t, "evt-fail", events[0].ID)
	assert.Equal(t, "evt-ok", events[1].ID)
}

func TestNotificationWorker_PanicRecovery(t *testing.T) {
	sub := NewMockSubscriber()
	mockSvc := NewMockNotificationService()
	log := logger.NewNopLogger()

	mockSvc.processFn = func(ctx context.Context, event *contracts.NotificationEvent) error {
		if event.ID == "evt-panic" {
			panic("simulated fatal template panic")
		}
		return nil
	}

	w := worker.NewNotificationWorker(sub, mockSvc, "notification-events", "notif-group", 1, 10, log)
	err := w.Start(context.Background())
	require.NoError(t, err)
	defer w.Stop()

	ctx := context.Background()

	// Deliver panicking event followed by normal event
	panicPayload, _ := makeTestEvent("evt-panic")
	_ = sub.Deliver(ctx, "panic-key", panicPayload)

	normalPayload, _ := makeTestEvent("evt-normal")
	_ = sub.Deliver(ctx, "normal-key", normalPayload)

	require.Eventually(t, func() bool {
		return mockSvc.GetCount() == 2
	}, 2*time.Second, 10*time.Millisecond, "worker must recover from panic and process subsequent normal event")

	events := mockSvc.GetEvents()
	require.Len(t, events, 2)
	assert.Equal(t, "evt-normal", events[1].ID)
}

// ============================================================================
// 7. Lifecycle Edge Cases
// ============================================================================

func TestNotificationWorker_Lifecycle_EdgeCases(t *testing.T) {
	t.Run("NilSubscriber", func(t *testing.T) {
		mockSvc := NewMockNotificationService()
		w := worker.NewNotificationWorker(nil, mockSvc, "topic", "group", 2, 10, nil)
		err := w.Start(context.Background())
		assert.NoError(t, err, "Start with nil subscriber must return nil without panic")
		assert.True(t, w.IsRunning())
		w.Stop()
		assert.False(t, w.IsRunning())
	})

	t.Run("StopBeforeStart", func(t *testing.T) {
		sub := NewMockSubscriber()
		mockSvc := NewMockNotificationService()
		w := worker.NewNotificationWorker(sub, mockSvc, "topic", "group", 2, 10, nil)
		w.Stop()

		err := w.Start(context.Background())
		assert.True(t, errors.Is(err, worker.ErrWorkerStopped), "starting stopped worker must return ErrWorkerStopped")
	})

	t.Run("DoubleStart", func(t *testing.T) {
		sub := NewMockSubscriber()
		mockSvc := NewMockNotificationService()
		w := worker.NewNotificationWorker(sub, mockSvc, "topic", "group", 2, 10, nil)
		err := w.Start(context.Background())
		require.NoError(t, err)
		defer w.Stop()

		err = w.Start(context.Background())
		assert.True(t, errors.Is(err, worker.ErrWorkerAlreadyStarted), "double Start must return ErrWorkerAlreadyStarted")
	})

	t.Run("MultipleSequentialStops", func(t *testing.T) {
		sub := NewMockSubscriber()
		mockSvc := NewMockNotificationService()
		w := worker.NewNotificationWorker(sub, mockSvc, "topic", "group", 2, 10, nil)
		err := w.Start(context.Background())
		require.NoError(t, err)

		// Calling Stop multiple times sequentially must be idempotent and safe
		w.Stop()
		w.Stop()
		w.Stop()
	})

	t.Run("ConcurrentStops", func(t *testing.T) {
		sub := NewMockSubscriber()
		mockSvc := NewMockNotificationService()
		w := worker.NewNotificationWorker(sub, mockSvc, "topic", "group", 2, 10, nil)
		err := w.Start(context.Background())
		require.NoError(t, err)

		var wg sync.WaitGroup
		for i := 0; i < 10; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				w.Stop()
			}()
		}
		wg.Wait()
	})
}

// ============================================================================
// 8. MemoryBus End-to-End Integration Test
// ============================================================================

func TestNotificationWorker_WithMemoryBusIntegration(t *testing.T) {
	bus := messaging.NewMemoryBus()
	defer bus.Close()

	mockSvc := NewMockNotificationService()
	log := logger.NewNopLogger()

	w := worker.NewNotificationWorker(bus, mockSvc, contracts.TopicNotificationEvents, "test-group", 3, 20, log)
	err := w.Start(context.Background())
	require.NoError(t, err)

	const count = 10
	var wg sync.WaitGroup
	wg.Add(count)

	mockSvc.processFn = func(ctx context.Context, event *contracts.NotificationEvent) error {
		wg.Done()
		return nil
	}

	for i := 1; i <= count; i++ {
		payload, _ := makeTestEvent(fmt.Sprintf("evt-bus-%03d", i))
		err := bus.Publish(context.Background(), contracts.TopicNotificationEvents, fmt.Sprintf("k-%d", i), payload)
		require.NoError(t, err)
	}

	wg.Wait()
	w.Stop()

	assert.Equal(t, count, mockSvc.GetCount(), "all 10 events published to MemoryBus must be processed")
}
