package worker_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/worker"
)

// ============================================================================
// Empirical Challenger Stress Test Suite for internal/worker
// ============================================================================

// 1. Stress Test: Bounded Concurrency Under Heavy Saturation (workerCount = 3)
// Asserts that under high concurrent load (300 events from 20 producers), active concurrency NEVER exceeds 3.
func TestStress_BoundedConcurrency_StrictBound(t *testing.T) {
	const (
		workerCount   = 3
		queueSize     = 300
		totalEvents   = 300
		producerCount = 20
	)

	sub := NewMockSubscriber()
	mockSvc := NewMockNotificationService()
	log := logger.NewNopLogger()

	var (
		activeWorkers int32
		maxObserved   int32
		completedJobs int32
		wgCompleted   sync.WaitGroup
	)

	wgCompleted.Add(totalEvents)

	mockSvc.processFn = func(ctx context.Context, event *contracts.NotificationEvent) error {
		cur := atomic.AddInt32(&activeWorkers, 1)
		defer atomic.AddInt32(&activeWorkers, -1)

		// Record maximum concurrent executions
		for {
			max := atomic.LoadInt32(&maxObserved)
			if cur <= max || atomic.CompareAndSwapInt32(&maxObserved, max, cur) {
				break
			}
		}

		// Strictly assert that concurrency never exceeds workerCount at any instant
		if cur > workerCount {
			t.Errorf("VIOLATION: active workers (%d) exceeded bounded workerCount (%d)", cur, workerCount)
		}

		// Realistic execution jitter (2-8ms)
		time.Sleep(time.Duration(2+rand.Intn(6)) * time.Millisecond)

		atomic.AddInt32(&completedJobs, 1)
		wgCompleted.Done()
		return nil
	}

	w := worker.NewNotificationWorker(sub, mockSvc, "notif-topic", "notif-group", workerCount, queueSize, log)
	ctx := context.Background()
	require.NoError(t, w.Start(ctx))

	// Launch concurrent producers
	eventsPerProducer := totalEvents / producerCount
	var wgProducers sync.WaitGroup

	for p := 0; p < producerCount; p++ {
		wgProducers.Add(1)
		go func(producerID int) {
			defer wgProducers.Done()
			for i := 0; i < eventsPerProducer; i++ {
				evtID := fmt.Sprintf("evt-bound-%d-%d", producerID, i)
				payload, _ := makeTestEvent(evtID)
				err := sub.Deliver(ctx, fmt.Sprintf("k-%d-%d", producerID, i), payload)
				if err != nil {
					t.Errorf("producer %d failed to deliver event %s: %v", producerID, evtID, err)
				}
			}
		}(p)
	}

	wgProducers.Wait()

	// Await completion of all jobs with generous timeout
	done := make(chan struct{})
	go func() {
		wgCompleted.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for 300 bounded concurrency events to finish")
	}

	w.Stop()

	finalMax := atomic.LoadInt32(&maxObserved)
	finalCompleted := atomic.LoadInt32(&completedJobs)

	t.Logf("Bounded concurrency stress test complete: completed=%d, peakConcurrency=%d (limit=%d)",
		finalCompleted, finalMax, workerCount)

	assert.Equal(t, int32(totalEvents), finalCompleted, "all 300 jobs must be processed")
	assert.LessOrEqual(t, int(finalMax), workerCount, "peak concurrency must never exceed workerCount of 3")
	assert.Greater(t, int(finalMax), 1, "concurrency should be greater than 1 under saturation")
}

// 2. Stress Test: Graceful Shutdown Drain with 120 Messages (100+ Requirement) Without Loss
// Asserts that triggering Stop() with 120 messages in queue drains 100% of messages with 0 dropped.
func TestStress_GracefulShutdownDrain_120Messages_ZeroLoss(t *testing.T) {
	const (
		workerCount = 4
		queueSize   = 150
		totalJobs   = 120 // Exceeds 100+ requirement
	)

	sub := NewMockSubscriber()
	mockSvc := NewMockNotificationService()
	log := logger.NewNopLogger()

	var (
		mu           sync.Mutex
		processedIDs = make(map[string]int)
	)

	mockSvc.processFn = func(ctx context.Context, event *contracts.NotificationEvent) error {
		// Small sleep to ensure items queue up in buffer
		time.Sleep(3 * time.Millisecond)
		mu.Lock()
		processedIDs[event.ID]++
		mu.Unlock()
		return nil
	}

	w := worker.NewNotificationWorker(sub, mockSvc, "drain-topic", "drain-group", workerCount, queueSize, log)
	ctx := context.Background()
	require.NoError(t, w.Start(ctx))

	// Rapidly inject all 120 messages into the buffered queue
	for i := 1; i <= totalJobs; i++ {
		id := fmt.Sprintf("drain-120-evt-%04d", i)
		payload, _ := makeTestEvent(id)
		err := sub.Deliver(ctx, fmt.Sprintf("k-%d", i), payload)
		require.NoError(t, err, "enqueue of job %d must succeed", i)
	}

	// Confirm that items actually landed in queue
	initialLen := w.QueueLen()
	t.Logf("Queue length prior to Stop(): %d", initialLen)

	// Initiate graceful shutdown drain
	drainStart := time.Now()
	w.Stop()
	drainDuration := time.Since(drainStart)

	t.Logf("Graceful shutdown drain of %d jobs completed in %v", totalJobs, drainDuration)

	// Invariants after Stop() finishes:
	assert.False(t, w.IsRunning(), "worker must report not running after Stop()")
	assert.Equal(t, 0, w.QueueLen(), "queue must be completely empty after drain")

	mu.Lock()
	defer mu.Unlock()

	assert.Equal(t, totalJobs, len(processedIDs), "exactly 120 unique jobs must be processed without loss")

	// Verify every single ID was processed exactly once
	for i := 1; i <= totalJobs; i++ {
		id := fmt.Sprintf("drain-120-evt-%04d", i)
		count, exists := processedIDs[id]
		assert.True(t, exists, "missing job: %s was lost during drain", id)
		assert.Equal(t, 1, count, "job %s processed multiple times (%d)", id, count)
	}
}

// 3. Stress Test: Buffer Backpressure & Context Timeout Under Heavy Saturation
// Asserts that when the buffer is full, subscriber blocks and returns context.DeadlineExceeded on timeout,
// and gracefully resumes once worker capacity is freed.
func TestStress_BufferBackpressure_UnderLoad(t *testing.T) {
	const (
		workerCount = 2
		queueSize   = 5
	)

	sub := NewMockSubscriber()
	mockSvc := NewMockNotificationService()
	log := logger.NewNopLogger()

	workerRelease := make(chan struct{})
	workerStarted := make(chan struct{}, workerCount)

	mockSvc.processFn = func(ctx context.Context, event *contracts.NotificationEvent) error {
		select {
		case workerStarted <- struct{}{}:
		default:
		}
		<-workerRelease
		return nil
	}

	w := worker.NewNotificationWorker(sub, mockSvc, "bp-topic", "bp-group", workerCount, queueSize, log)
	ctx := context.Background()
	require.NoError(t, w.Start(ctx))

	// 1. Deliver 2 events to saturate the 2 worker goroutines
	for i := 1; i <= workerCount; i++ {
		payload, _ := makeTestEvent(fmt.Sprintf("evt-active-%d", i))
		require.NoError(t, sub.Deliver(ctx, fmt.Sprintf("k-act-%d", i), payload))
	}

	// Wait for both workers to enter processing
	for i := 0; i < workerCount; i++ {
		select {
		case <-workerStarted:
		case <-time.After(2 * time.Second):
			t.Fatalf("worker %d failed to start processing", i)
		}
	}

	// 2. Deliver 5 events to saturate the queue buffer (queueSize = 5)
	for i := 1; i <= queueSize; i++ {
		payload, _ := makeTestEvent(fmt.Sprintf("evt-buf-%d", i))
		require.NoError(t, sub.Deliver(ctx, fmt.Sprintf("k-buf-%d", i), payload))
	}

	assert.Equal(t, queueSize, w.QueueLen(), "buffer must be 100%% saturated (5 items)")

	// 3. Attempt 10 concurrent deliveries with a tight 30ms timeout: All must block and time out
	const timedOutProducers = 10
	var wgTimeout sync.WaitGroup
	timeoutErrors := make([]error, timedOutProducers)

	for i := 0; i < timedOutProducers; i++ {
		wgTimeout.Add(1)
		go func(idx int) {
			defer wgTimeout.Done()
			shortCtx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer cancel()

			payload, _ := makeTestEvent(fmt.Sprintf("evt-timeout-%d", idx))
			timeoutErrors[idx] = sub.Deliver(shortCtx, fmt.Sprintf("k-to-%d", idx), payload)
		}(i)
	}

	wgTimeout.Wait()

	// All 10 must have failed with DeadlineExceeded
	for idx, err := range timeoutErrors {
		require.Error(t, err, "producer %d should have timed out due to backpressure", idx)
		assert.True(t, errors.Is(err, context.DeadlineExceeded), "producer %d error must be DeadlineExceeded, got: %v", idx, err)
	}

	// Buffer must still contain the 5 saturated items
	assert.Equal(t, queueSize, w.QueueLen())

	// 4. Release blocked workers so buffer drains
	close(workerRelease)

	// Wait until buffer drains
	require.Eventually(t, func() bool {
		return w.QueueLen() == 0
	}, 3*time.Second, 10*time.Millisecond, "queue should drain once workers are released")

	// 5. Subsequent delivery must now succeed immediately
	newPayload, _ := makeTestEvent("evt-after-backpressure")
	require.NoError(t, sub.Deliver(ctx, "k-after", newPayload))

	w.Stop()
}

// 4. Stress Test: Multiple Concurrent Stop() Calls Under Heavy In-Flight Load
// Asserts that 50 concurrent goroutines calling Stop() simultaneously cause zero panics, deadlocks, or races.
func TestStress_ConcurrentStop_IdempotenceAndNoDeadlock(t *testing.T) {
	const (
		workerCount   = 5
		queueSize     = 100
		initialEvents = 50
		stopCallers   = 50
	)

	sub := NewMockSubscriber()
	mockSvc := NewMockNotificationService()
	log := logger.NewNopLogger()

	var processedCount int32

	mockSvc.processFn = func(ctx context.Context, event *contracts.NotificationEvent) error {
		time.Sleep(2 * time.Millisecond)
		atomic.AddInt32(&processedCount, 1)
		return nil
	}

	w := worker.NewNotificationWorker(sub, mockSvc, "concurrent-stop-topic", "stop-group", workerCount, queueSize, log)
	ctx := context.Background()
	require.NoError(t, w.Start(ctx))

	// Enqueue 50 jobs
	for i := 1; i <= initialEvents; i++ {
		payload, _ := makeTestEvent(fmt.Sprintf("evt-cs-%03d", i))
		require.NoError(t, sub.Deliver(ctx, fmt.Sprintf("k-%d", i), payload))
	}

	// Concurrently invoke Stop() from 50 goroutines simultaneously
	var wgStop sync.WaitGroup
	stopCompleted := make(chan struct{})

	for i := 0; i < stopCallers; i++ {
		wgStop.Add(1)
		go func() {
			defer wgStop.Done()
			w.Stop()
		}()
	}

	go func() {
		wgStop.Wait()
		close(stopCompleted)
	}()

	select {
	case <-stopCompleted:
		// Succeeded cleanly without deadlock
	case <-time.After(5 * time.Second):
		t.Fatal("DEADLOCK: Concurrent Stop() invocations deadlocked!")
	}

	assert.False(t, w.IsRunning(), "worker must report not running")
	assert.Equal(t, int32(initialEvents), atomic.LoadInt32(&processedCount), "all initial events must be drained")

	// Subsequent Deliver must be rejected with ErrWorkerStopped
	postPayload, _ := makeTestEvent("evt-post-stop")
	err := sub.Deliver(context.Background(), "k-post", postPayload)
	require.Error(t, err)
	assert.True(t, errors.Is(err, worker.ErrWorkerStopped))

	// Calling Stop() again sequentially must be a fast no-op
	w.Stop()
}

// 5. Stress Test: Panic Resilience During Graceful Drain
// Asserts that when jobs panic during drain, the worker loop survives, recovers, and finishes draining all remaining jobs.
func TestStress_PanicResilienceDuringGracefulDrain(t *testing.T) {
	const (
		workerCount = 3
		queueSize   = 120
		totalJobs   = 100
	)

	sub := NewMockSubscriber()
	mockSvc := NewMockNotificationService()
	log := logger.NewNopLogger()

	var (
		attempts atomic.Int32
		panics   atomic.Int32
		success  atomic.Int32
	)

	mockSvc.processFn = func(ctx context.Context, event *contracts.NotificationEvent) error {
		attempts.Add(1)
		time.Sleep(2 * time.Millisecond)

		// Every 4th event deliberately panics
		var idx int
		fmt.Sscanf(event.ID, "panic-evt-%d", &idx)
		if idx%4 == 0 {
			panics.Add(1)
			panic(fmt.Sprintf("deliberate panic for job %d", idx))
		}

		success.Add(1)
		return nil
	}

	w := worker.NewNotificationWorker(sub, mockSvc, "panic-topic", "panic-group", workerCount, queueSize, log)
	ctx := context.Background()
	require.NoError(t, w.Start(ctx))

	// Deliver 100 jobs
	for i := 1; i <= totalJobs; i++ {
		payload, _ := makeTestEvent(fmt.Sprintf("panic-evt-%d", i))
		require.NoError(t, sub.Deliver(ctx, fmt.Sprintf("k-%d", i), payload))
	}

	// Trigger Stop() immediately to drain all jobs (both panicking and succeeding)
	drainDone := make(chan struct{})
	go func() {
		w.Stop()
		close(drainDone)
	}()

	select {
	case <-drainDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out draining jobs with panics")
	}

	t.Logf("Panic resilience results: attempts=%d, panics=%d, success=%d",
		attempts.Load(), panics.Load(), success.Load())

	assert.Equal(t, int32(totalJobs), attempts.Load(), "every single job must be attempted despite panics")
	assert.Equal(t, int32(25), panics.Load(), "exactly 25 jobs should have panicked")
	assert.Equal(t, int32(75), success.Load(), "exactly 75 jobs should have succeeded")
	assert.Equal(t, 0, w.QueueLen(), "queue must be 0 after drain")
}

// 6. Stress Test: Hostile Boundary Conditions
// Tests Start() with pre-cancelled context, empty queue drain, and zero parameter fallbacks.
func TestStress_HostileBoundaryConditions(t *testing.T) {
	t.Run("CancelledContextWhenQueueFull", func(t *testing.T) {
		sub := NewMockSubscriber()
		mockSvc := NewMockNotificationService()
		workerBlock := make(chan struct{})
		mockSvc.processFn = func(ctx context.Context, event *contracts.NotificationEvent) error {
			<-workerBlock
			return nil
		}

		w := worker.NewNotificationWorker(sub, mockSvc, "t", "g", 1, 1, nil)
		require.NoError(t, w.Start(context.Background()))
		defer func() {
			close(workerBlock)
			w.Stop()
		}()

		// Event 1 takes the 1 worker
		p1, _ := makeTestEvent("e1")
		require.NoError(t, sub.Deliver(context.Background(), "k1", p1))

		// Event 2 fills the buffer
		p2, _ := makeTestEvent("e2")
		require.NoError(t, sub.Deliver(context.Background(), "k2", p2))

		// Queue is now 100% full. Deliver with pre-cancelled context MUST return error
		cancelledCtx, cancel := context.WithCancel(context.Background())
		cancel()

		p3, _ := makeTestEvent("e3")
		err := sub.Deliver(cancelledCtx, "k3", p3)
		require.Error(t, err, "delivering with cancelled context when queue is full must return error")
		assert.True(t, errors.Is(err, context.Canceled))
	})

	t.Run("EmptyQueueImmediateDrain", func(t *testing.T) {
		sub := NewMockSubscriber()
		mockSvc := NewMockNotificationService()
		w := worker.NewNotificationWorker(sub, mockSvc, "t", "g", 5, 50, nil)

		require.NoError(t, w.Start(context.Background()))
		// Immediately stop with 0 jobs queued
		start := time.Now()
		w.Stop()
		assert.Less(t, time.Since(start), 100*time.Millisecond, "empty drain should be practically instantaneous")
		assert.False(t, w.IsRunning())
	})

	t.Run("NegativeParametersFallback", func(t *testing.T) {
		w := worker.NewNotificationWorker(nil, nil, "t", "g", -10, -50, nil)
		assert.Equal(t, worker.DefaultWorkerCount, w.WorkerCount())
		assert.Equal(t, worker.DefaultQueueSize, w.QueueSize())
	})
}


// 7. Stress Test: Continuous Concurrent Ingestion During Stop()
// Repeatedly fires rapid concurrent deliveries while Stop() is called to empirically prove that
// "send on closed channel" panic NEVER occurs under race conditions.
func TestStress_ContinuousIngestionDuringStop_ZeroPanics(t *testing.T) {
	for iteration := 1; iteration <= 15; iteration++ {
		sub := NewMockSubscriber()
		mockSvc := NewMockNotificationService()
		log := logger.NewNopLogger()

		w := worker.NewNotificationWorker(sub, mockSvc, "race-topic", "race-group", 4, 20, log)
		require.NoError(t, w.Start(context.Background()))

		var (
			wgProducers sync.WaitGroup
			stopSignal  = make(chan struct{})
			accepted    atomic.Int32
			rejected    atomic.Int32
		)

		const producers = 10
		for p := 0; p < producers; p++ {
			wgProducers.Add(1)
			go func(pID int) {
				defer wgProducers.Done()
				counter := 0
				for {
					select {
					case <-stopSignal:
						return
					default:
						counter++
						payload, _ := makeTestEvent(fmt.Sprintf("iter-%d-p-%d-e-%d", iteration, pID, counter))
						err := sub.Deliver(context.Background(), "k", payload)
						if err == nil {
							accepted.Add(1)
						} else if errors.Is(err, worker.ErrWorkerStopped) {
							rejected.Add(1)
						}
					}
				}
			}(p)
		}

		// Let ingestion run briefly, then trigger Stop()
		time.Sleep(5 * time.Millisecond)
		w.Stop()

		// Signal producers to finish
		close(stopSignal)
		wgProducers.Wait()

		// Assert invariant: all accepted jobs were fully processed
		assert.Equal(t, int(accepted.Load()), mockSvc.GetCount(),
			"iteration %d: all accepted jobs must be processed (accepted=%d, processed=%d)",
			iteration, accepted.Load(), mockSvc.GetCount())
		assert.Equal(t, 0, w.QueueLen())
	}
}

// 8. Stress Test: Job Timeout Enforcement
// Confirms that SetJobTimeout configures a hard context deadline passed to ProcessNotification.
func TestStress_JobTimeoutEnforcement(t *testing.T) {
	sub := NewMockSubscriber()
	mockSvc := NewMockNotificationService()
	log := logger.NewNopLogger()

	timeoutObserved := make(chan error, 1)

	mockSvc.processFn = func(ctx context.Context, event *contracts.NotificationEvent) error {
		select {
		case <-ctx.Done():
			timeoutObserved <- ctx.Err()
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
			timeoutObserved <- nil
			return nil
		}
	}

	w := worker.NewNotificationWorker(sub, mockSvc, "to-topic", "to-group", 1, 5, log)
	// Override job timeout to 30ms
	w.SetJobTimeout(30 * time.Millisecond)

	require.NoError(t, w.Start(context.Background()))
	defer w.Stop()

	payload, _ := makeTestEvent("evt-to-enforced")
	require.NoError(t, sub.Deliver(context.Background(), "k", payload))

	select {
	case err := <-timeoutObserved:
		require.Error(t, err, "worker job should have timed out after configured deadline")
		assert.True(t, errors.Is(err, context.DeadlineExceeded))
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for job timeout enforcement")
	}
}
