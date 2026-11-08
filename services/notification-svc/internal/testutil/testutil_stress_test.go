package testutil_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/testutil"
)

// ============================================================================
// 1. Stress Test: MockSenders Under 150+ Concurrent Goroutines
// ============================================================================

func TestStress_MockSenders_HighConcurrency(t *testing.T) {
	senders := testutil.NewMockSenders()
	ctx := context.Background()

	const (
		numSenders      = 150
		messagesPerSend = 50
	)

	var (
		wg             sync.WaitGroup
		stopObservers  = make(chan struct{})
		emailsSent     int64
		telegramsSent  int64
		resetCount     int64
		readCount      int64
		waitReads      int64
	)

	// Observer goroutine 1: Rapidly reading sent mail / telegram counts
	go func() {
		for {
			select {
			case <-stopObservers:
				return
			default:
				_ = len(senders.Email.GetSentMails())
				_ = senders.Telegram.Count()
				atomic.AddInt64(&readCount, 1)
			}
		}
	}()

	// Observer goroutine 2: Calling Reset() frequently under active concurrency
	go func() {
		for {
			select {
			case <-stopObservers:
				return
			default:
				senders.Reset()
				atomic.AddInt64(&resetCount, 1)
				time.Sleep(10 * time.Microsecond)
			}
		}
	}()

	// Observer goroutine 3: Calling WaitForEmail and WaitForTelegram concurrently
	go func() {
		for {
			select {
			case <-stopObservers:
				return
			default:
				_, _ = senders.WaitForEmail(500 * time.Microsecond)
				_, _ = senders.WaitForTelegram(500 * time.Microsecond)
				atomic.AddInt64(&waitReads, 1)
			}
		}
	}()

	// Launch 150 concurrent sender goroutines
	wg.Add(numSenders)
	for i := 0; i < numSenders; i++ {
		go func(workerID int) {
			defer wg.Done()
			for j := 0; j < messagesPerSend; j++ {
				if workerID%2 == 0 {
					err := senders.SendEmail(
						ctx,
						fmt.Sprintf("user%d@zentrix.io", workerID),
						fmt.Sprintf("Subject %d-%d", workerID, j),
						"<h1>Hello</h1>",
						"Hello",
					)
					if err == nil {
						atomic.AddInt64(&emailsSent, 1)
					}
				} else {
					err := senders.SendMessage(
						ctx,
						fmt.Sprintf("-100%d", workerID),
						fmt.Sprintf("Telegram alert %d-%d", workerID, j),
					)
					if err == nil {
						atomic.AddInt64(&telegramsSent, 1)
					}
				}
			}
		}(i)
	}

	wg.Wait()
	close(stopObservers)

	t.Logf("MockSenders stress completed: %d emails sent, %d telegrams sent, %d resets, %d reads, %d waitReads",
		atomic.LoadInt64(&emailsSent),
		atomic.LoadInt64(&telegramsSent),
		atomic.LoadInt64(&resetCount),
		atomic.LoadInt64(&readCount),
		atomic.LoadInt64(&waitReads),
	)

	assert.Positive(t, atomic.LoadInt64(&emailsSent))
	assert.Positive(t, atomic.LoadInt64(&telegramsSent))
	assert.Positive(t, atomic.LoadInt64(&resetCount))
}

// ============================================================================
// 2. Stress Test: WaitForEmail & WaitForTelegram Rapid Delivery & Timeout
// ============================================================================

func TestStress_WaitForNotification_RapidDelivery(t *testing.T) {
	senders := testutil.NewMockSenders()
	ctx := context.Background()

	const count = 50

	// Rapid email delivery
	for i := 0; i < count; i++ {
		err := senders.SendEmail(ctx, fmt.Sprintf("rapid%d@zentrix.io", i), "Rapid", "<p>R</p>", "R")
		require.NoError(t, err)

		rec, err := senders.WaitForEmail(200 * time.Millisecond)
		require.NoError(t, err, "must receive email %d within timeout", i)
		require.NotNil(t, rec)
		assert.Equal(t, fmt.Sprintf("rapid%d@zentrix.io", i), rec.To)
	}

	// Rapid telegram delivery
	for i := 0; i < count; i++ {
		err := senders.SendMessage(ctx, fmt.Sprintf("-100%d", i), fmt.Sprintf("TG-%d", i))
		require.NoError(t, err)

		rec, err := senders.WaitForTelegram(200 * time.Millisecond)
		require.NoError(t, err, "must receive telegram %d within timeout", i)
		require.NotNil(t, rec)
		assert.Equal(t, fmt.Sprintf("-100%d", i), rec.ChatID)
	}
}

func TestStress_WaitForNotification_TimeoutConditions(t *testing.T) {
	senders := testutil.NewMockSenders()

	// 1. Timeout when no email has been sent
	start := time.Now()
	rec, err := senders.WaitForEmail(25 * time.Millisecond)
	elapsed := time.Since(start)

	assert.Error(t, err)
	assert.Nil(t, rec)
	assert.Contains(t, err.Error(), "timeout waiting for email")
	assert.GreaterOrEqual(t, elapsed, 20*time.Millisecond)

	// 2. Timeout when no Telegram message has been sent
	start = time.Now()
	tgRec, err := senders.WaitForTelegram(25 * time.Millisecond)
	elapsed = time.Since(start)

	assert.Error(t, err)
	assert.Nil(t, tgRec)
	assert.Contains(t, err.Error(), "timeout waiting for telegram")
	assert.GreaterOrEqual(t, elapsed, 20*time.Millisecond)
}

func TestStress_MockSenders_BufferOverflowSafety(t *testing.T) {
	senders := testutil.NewMockSenders()
	ctx := context.Background()

	// Send 300 emails (channel buffer capacity is 100)
	// Must NOT block indefinitely when buffer is full
	done := make(chan struct{})
	go func() {
		for i := 0; i < 300; i++ {
			_ = senders.SendEmail(ctx, "overflow@zentrix.io", "Overflow", "body", "body")
		}
		close(done)
	}()

	select {
	case <-done:
		// Succeeded without blocking
	case <-time.After(2 * time.Second):
		t.Fatal("SendEmail blocked indefinitely on saturated channel buffer")
	}

	// All 300 emails must be in Email.GetSentMails()
	assert.Equal(t, 300, len(senders.Email.GetSentMails()))
}

// ============================================================================
// 3. Stress Test: MockSubscriber Under High Concurrent Delivery & Dynamic Handlers
// ============================================================================

func TestStress_MockSubscriber_ConcurrentDelivery(t *testing.T) {
	sub := testutil.NewMockSubscriber()
	ctx := context.Background()

	var (
		processedCount int64
		handlerErrors  int64
	)

	handler := func(ctx context.Context, key string, payload []byte) error {
		if len(payload) == 0 {
			atomic.AddInt64(&handlerErrors, 1)
			return errors.New("empty payload")
		}
		atomic.AddInt64(&processedCount, 1)
		return nil
	}

	err := sub.Subscribe(ctx, "notification-events", "test-group", handler)
	require.NoError(t, err)

	const (
		numWorkers     = 100
		eventsPerWorker = 30
		totalExpected  = numWorkers * eventsPerWorker
	)

	var wg sync.WaitGroup
	wg.Add(numWorkers)

	for i := 0; i < numWorkers; i++ {
		go func(workerID int) {
			defer wg.Done()
			for j := 0; j < eventsPerWorker; j++ {
				evt := testutil.ValidWalletOtpEvent(
					fmt.Sprintf("evt-%d-%d", workerID, j),
					"123456",
				)
				err := sub.DeliverEvent(ctx, evt)
				if err != nil {
					t.Errorf("DeliverEvent failed: %v", err)
				}
			}
		}(i)
	}

	wg.Wait()

	assert.Equal(t, int64(totalExpected), atomic.LoadInt64(&processedCount))
	assert.Equal(t, int64(0), atomic.LoadInt64(&handlerErrors))
	assert.Equal(t, totalExpected, sub.DeliveredCount())
}

func TestStress_MockSubscriber_ConcurrentCloseAndDeliver(t *testing.T) {
	sub := testutil.NewMockSubscriber()
	ctx := context.Background()

	var deliveredCount int64
	handler := func(ctx context.Context, key string, payload []byte) error {
		atomic.AddInt64(&deliveredCount, 1)
		return nil
	}

	require.NoError(t, sub.Subscribe(ctx, "topic", "group", handler))

	const numRoutines = 50
	var (
		wg           sync.WaitGroup
		closedErrors int64
		successSends int64
	)

	wg.Add(numRoutines)
	for i := 0; i < numRoutines; i++ {
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				err := sub.Deliver(ctx, fmt.Sprintf("k-%d-%d", id, j), []byte("payload"))
				if errors.Is(err, messaging.ErrSubscriberClosed) {
					atomic.AddInt64(&closedErrors, 1)
				} else if err == nil {
					atomic.AddInt64(&successSends, 1)
				}
			}
		}(i)
	}

	// Close subscriber concurrently while workers are delivering
	time.Sleep(500 * time.Microsecond)
	_ = sub.Close()

	wg.Wait()

	t.Logf("Concurrent close test: successSends=%d, closedErrors=%d, totalDeliveries=%d",
		atomic.LoadInt64(&successSends),
		atomic.LoadInt64(&closedErrors),
		sub.DeliveredCount(),
	)

	assert.False(t, sub.IsSubscribed())
	// Total deliveries recorded must equal successSends
	assert.Equal(t, int(atomic.LoadInt64(&successSends)), sub.DeliveredCount())
}

func TestStress_MockSubscriber_EdgeCasesAndFailures(t *testing.T) {
	sub := testutil.NewMockSubscriber()
	ctx := context.Background()

	// 1. Deliver before Subscribe -> must return error, not panic
	err := sub.Deliver(ctx, "key-1", []byte("payload"))
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "handler not registered")

	// 2. DeliverEvent with nil event -> must return error, not panic
	err = sub.DeliverEvent(ctx, nil)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "event cannot be nil")

	// 3. Error injection on Subscribe
	injectedErr := errors.New("kafka broker connection refused")
	sub.SetSubscribeError(injectedErr)

	dummyHandler := func(ctx context.Context, key string, payload []byte) error { return nil }
	err = sub.Subscribe(ctx, "topic", "group", dummyHandler)
	assert.ErrorIs(t, err, injectedErr)
	assert.False(t, sub.IsSubscribed())

	// Clear error and retry Subscribe
	sub.ClearSubscribeError()
	err = sub.Subscribe(ctx, "topic", "group", dummyHandler)
	assert.NoError(t, err)
	assert.True(t, sub.IsSubscribed())

	// 4. Subscribe on closed subscriber returns ErrSubscriberClosed
	require.NoError(t, sub.Close())
	err = sub.Subscribe(ctx, "topic", "group", dummyHandler)
	assert.ErrorIs(t, err, messaging.ErrSubscriberClosed)
}
