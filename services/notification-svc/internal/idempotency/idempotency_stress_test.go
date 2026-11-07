package idempotency_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/idempotency"
)

// threadSafeMockRedis simulates Redis atomic SETNX behavior under concurrent load.
type threadSafeMockRedis struct {
	redis.Cmdable
	mu      sync.Mutex
	storage map[string]time.Time
	failErr error
}

func newThreadSafeMockRedis() *threadSafeMockRedis {
	return &threadSafeMockRedis{
		storage: make(map[string]time.Time),
	}
}

func (m *threadSafeMockRedis) SetNX(ctx context.Context, key string, value interface{}, expiration time.Duration) *redis.BoolCmd {
	if err := ctx.Err(); err != nil {
		return redis.NewBoolResult(false, err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.failErr != nil {
		return redis.NewBoolResult(false, m.failErr)
	}

	now := time.Now()
	if exp, exists := m.storage[key]; exists && exp.After(now) {
		return redis.NewBoolResult(false, nil)
	}

	m.storage[key] = now.Add(expiration)
	return redis.NewBoolResult(true, nil)
}

func (m *threadSafeMockRedis) SetFailure(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failErr = err
}

// TestStress_InMemoryDeduplicator_SingleWinner_100Goroutines confirms that when 100+ goroutines
// concurrently contest the exact same event ID, exactly ONE goroutine receives true and all others receive false.
func TestStress_InMemoryDeduplicator_SingleWinner_100Goroutines(t *testing.T) {
	dedup := idempotency.NewInMemoryDeduplicator(10*time.Minute, 1*time.Minute)
	defer dedup.Close()

	const concurrency = 150
	const targetEventID = "stress-event-dup-contest"

	var wg sync.WaitGroup
	var startBarrier = make(chan struct{})
	var winners int64
	var losers int64
	var errCount int64

	ctx := context.Background()

	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startBarrier // wait for barrier release to maximize contention

			ok, err := dedup.ShouldProcess(ctx, targetEventID)
			if err != nil {
				atomic.AddInt64(&errCount, 1)
				return
			}
			if ok {
				atomic.AddInt64(&winners, 1)
			} else {
				atomic.AddInt64(&losers, 1)
			}
		}()
	}

	// Release all goroutines simultaneously
	close(startBarrier)
	wg.Wait()

	assert.Equal(t, int64(0), errCount, "expected 0 errors during concurrent deduplication")
	assert.Equal(t, int64(1), winners, "expected exactly 1 winner for the contested event ID")
	assert.Equal(t, int64(concurrency-1), losers, "expected all other goroutines to be detected as duplicates")
}

// TestStress_InMemoryDeduplicator_MultiEvent_HighContention tests 50 distinct events
// each contested by 10 concurrent goroutines (500 total goroutines) under high load.
func TestStress_InMemoryDeduplicator_MultiEvent_HighContention(t *testing.T) {
	dedup := idempotency.NewInMemoryDeduplicator(10*time.Minute, 1*time.Minute)
	defer dedup.Close()

	const numEvents = 50
	const goroutinesPerEvent = 10

	var wg sync.WaitGroup
	var startBarrier = make(chan struct{})
	var winnersPerEvent = make([]int64, numEvents)
	var errCount int64

	ctx := context.Background()

	for e := 0; e < numEvents; e++ {
		eventID := fmt.Sprintf("multi-event-%03d", e)
		eventIdx := e

		for g := 0; g < goroutinesPerEvent; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-startBarrier

				ok, err := dedup.ShouldProcess(ctx, eventID)
				if err != nil {
					atomic.AddInt64(&errCount, 1)
					return
				}
				if ok {
					atomic.AddInt64(&winnersPerEvent[eventIdx], 1)
				}
			}()
		}
	}

	close(startBarrier)
	wg.Wait()

	require.Equal(t, int64(0), errCount, "expected zero errors across all 500 goroutines")

	var totalWinners int64
	for e := 0; e < numEvents; e++ {
		assert.Equal(t, int64(1), winnersPerEvent[e], "event %d should have exactly 1 winner", e)
		totalWinners += winnersPerEvent[e]
	}
	assert.Equal(t, int64(numEvents), totalWinners, "total winners should equal number of distinct events")
}

// TestStress_InMemoryDeduplicator_ConcurrentEvictionUnderLoad verifies that rapid background
// evictions running concurrently with heavy read/write operations produce no data races, panics, or deadlocks.
func TestStress_InMemoryDeduplicator_ConcurrentEvictionUnderLoad(t *testing.T) {
	shortTTL := 15 * time.Millisecond
	cleanupInterval := 5 * time.Millisecond
	dedup := idempotency.NewInMemoryDeduplicator(shortTTL, cleanupInterval)
	defer dedup.Close()

	ctx := context.Background()
	const workerCount = 50
	const duration = 250 * time.Millisecond

	stopCh := make(chan struct{})
	time.AfterFunc(duration, func() {
		close(stopCh)
	})

	var wg sync.WaitGroup
	var totalOperations int64

	for i := 0; i < workerCount; i++ {
		workerID := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			seq := 0
			for {
				select {
				case <-stopCh:
					return
				default:
					seq++
					eventID := fmt.Sprintf("worker-%d-event-%d", workerID, seq%10)
					_, err := dedup.ShouldProcess(ctx, eventID)
					if err == nil {
						atomic.AddInt64(&totalOperations, 1)
					}
					// Micro-pause to allow scheduler interleaving with cleanupLoop
					time.Sleep(100 * time.Microsecond)
				}
			}
		}()
	}

	wg.Wait()
	assert.Greater(t, atomic.LoadInt64(&totalOperations), int64(100), "expected high volume of successful operations under concurrent eviction")
}

// TestStress_RedisDeduplicator_ConcurrentAtomicSETNX confirms atomic SETNX deduplication
// under 150 concurrent goroutines against a mock Redis client.
func TestStress_RedisDeduplicator_ConcurrentAtomicSETNX(t *testing.T) {
	mockRedis := newThreadSafeMockRedis()
	redisDedup := idempotency.NewRedisDeduplicator(mockRedis, 24*time.Hour, "notif:event:")
	defer redisDedup.Close()

	const concurrency = 150
	const eventID = "redis-contest-event-001"

	var wg sync.WaitGroup
	startBarrier := make(chan struct{})
	var winners int64
	var losers int64
	var errCount int64

	ctx := context.Background()

	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startBarrier

			ok, err := redisDedup.ShouldProcess(ctx, eventID)
			if err != nil {
				atomic.AddInt64(&errCount, 1)
				return
			}
			if ok {
				atomic.AddInt64(&winners, 1)
			} else {
				atomic.AddInt64(&losers, 1)
			}
		}()
	}

	close(startBarrier)
	wg.Wait()

	assert.Equal(t, int64(0), errCount)
	assert.Equal(t, int64(1), winners, "exactly one winner should claim the Redis SETNX key")
	assert.Equal(t, int64(concurrency-1), losers, "all other goroutines should see false")
}

// TestStress_FallbackDeduplicator_FailoverConcurrency tests 100 concurrent goroutines
// when Redis fails completely. All goroutines must fall back to in-memory, resulting in exactly ONE winner.
func TestStress_FallbackDeduplicator_FailoverConcurrency(t *testing.T) {
	mockRedis := newThreadSafeMockRedis()
	mockRedis.SetFailure(errors.New("connection to redis refused: 127.0.0.1:6379"))

	memDedup := idempotency.NewInMemoryDeduplicator(1*time.Hour, 5*time.Minute)
	defer memDedup.Close()

	redisDedup := idempotency.NewRedisDeduplicator(mockRedis, 1*time.Hour, "notif:event:")
	defer redisDedup.Close()

	log := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{Level: "error", Stdout: false}))
	fallbackDedup := idempotency.NewFallbackDeduplicator(redisDedup, memDedup, log)
	defer fallbackDedup.Close()

	const concurrency = 100
	const eventID = "failover-contest-event-999"

	var wg sync.WaitGroup
	startBarrier := make(chan struct{})
	var winners int64
	var losers int64
	var errCount int64

	ctx := context.Background()

	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startBarrier

			ok, err := fallbackDedup.ShouldProcess(ctx, eventID)
			if err != nil {
				atomic.AddInt64(&errCount, 1)
				return
			}
			if ok {
				atomic.AddInt64(&winners, 1)
			} else {
				atomic.AddInt64(&losers, 1)
			}
		}()
	}

	close(startBarrier)
	wg.Wait()

	assert.Equal(t, int64(0), errCount, "fallback must handle errors transparently")
	assert.Equal(t, int64(1), winners, "exactly one winner should claim the event in fallback storage")
	assert.Equal(t, int64(concurrency-1), losers, "all other goroutines must receive false")
}

// TestEdgeCase_Deduplicator_SpecialEventIDs tests unusual event IDs (unicode, UUID, slashes, whitespace, large strings).
func TestEdgeCase_Deduplicator_SpecialEventIDs(t *testing.T) {
	dedup := idempotency.NewInMemoryDeduplicator(1*time.Hour, 5*time.Minute)
	defer dedup.Close()

	ctx := context.Background()

	specialIDs := []string{
		"uuid:550e8400-e29b-41d4-a716-446655440000",
		"payout/tx#1234/retry?attempt=2",
		"sự-kiện-tiếng-việt-12345",
		"event:emoji:⚡🚀🎉",
		"a-very-long-event-id-" + string(make([]byte, 2048)),
	}

	for _, id := range specialIDs {
		t.Run(id[:min(len(id), 30)], func(t *testing.T) {
			ok1, err1 := dedup.ShouldProcess(ctx, id)
			require.NoError(t, err1)
			assert.True(t, ok1)

			ok2, err2 := dedup.ShouldProcess(ctx, id)
			require.NoError(t, err2)
			assert.False(t, ok2)
		})
	}
}

// min helper for slice bounds
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
