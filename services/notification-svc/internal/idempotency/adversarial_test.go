package idempotency_test

import (
	"context"
	"fmt"
	"net"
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

// getClosedTCPPort returns a loopback address on a port that is guaranteed closed.
func getClosedTCPPort(t *testing.T) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := listener.Addr().String()
	// Close immediately so connection attempts will be refused
	require.NoError(t, listener.Close())
	return addr
}

// ============================================================================
// ADVERSARIAL STRESS TESTS: FallbackDeduplicator with Offline / Dead Redis
// ============================================================================

func TestAdversarial_FallbackDeduplicator_RealOfflineRedis(t *testing.T) {
	deadAddr := getClosedTCPPort(t)

	// Configure real redis client against closed port with minimal timeout
	deadRedisClient := redis.NewClient(&redis.Options{
		Addr:        deadAddr,
		DialTimeout: 50 * time.Millisecond,
		ReadTimeout: 50 * time.Millisecond,
		MaxRetries:  0,
	})
	defer deadRedisClient.Close()

	primary := idempotency.NewRedisDeduplicator(deadRedisClient, 24*time.Hour, "notif:test:")
	fallbackMem := idempotency.NewInMemoryDeduplicator(24*time.Hour, time.Minute)
	defer fallbackMem.Close()

	log := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{Level: "info", Stdout: false}))
	dedup := idempotency.NewFallbackDeduplicator(primary, fallbackMem, log)
	defer dedup.Close()

	ctx := context.Background()

	// 1. First event: Primary will fail with "connect: connection refused"
	// Deduplicator MUST seamlessly fall back to memory without returning error or panicking
	ok, err := dedup.ShouldProcess(ctx, "evt-offline-100")
	require.NoError(t, err, "offline primary must not cause ShouldProcess to return an error")
	assert.True(t, ok, "first event must be accepted by fallback in-memory cache")

	// 2. Second event with same ID: Fallback in-memory cache MUST detect duplicate
	ok, err = dedup.ShouldProcess(ctx, "evt-offline-100")
	require.NoError(t, err)
	assert.False(t, ok, "duplicate event must be rejected by fallback in-memory cache")

	// 3. Different event ID: Fallback must accept
	ok, err = dedup.ShouldProcess(ctx, "evt-offline-200")
	require.NoError(t, err)
	assert.True(t, ok, "different event must be accepted by fallback cache")
}

func TestAdversarial_FallbackDeduplicator_NilLoggerOfflineRedis(t *testing.T) {
	deadAddr := getClosedTCPPort(t)

	deadRedisClient := redis.NewClient(&redis.Options{
		Addr:        deadAddr,
		DialTimeout: 50 * time.Millisecond,
		MaxRetries:  0,
	})
	defer deadRedisClient.Close()

	primary := idempotency.NewRedisDeduplicator(deadRedisClient, time.Hour, "notif:test:")
	fallbackMem := idempotency.NewInMemoryDeduplicator(time.Hour, time.Minute)
	defer fallbackMem.Close()

	// Nil logger must NOT cause nil-pointer dereference panic when logging warnings
	dedup := idempotency.NewFallbackDeduplicator(primary, fallbackMem, nil)
	defer dedup.Close()

	ok, err := dedup.ShouldProcess(context.Background(), "evt-nil-log")
	require.NoError(t, err)
	assert.True(t, ok)

	ok, err = dedup.ShouldProcess(context.Background(), "evt-nil-log")
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestAdversarial_FallbackDeduplicator_HighConcurrencyOfflineRedis(t *testing.T) {
	deadAddr := getClosedTCPPort(t)

	deadRedisClient := redis.NewClient(&redis.Options{
		Addr:        deadAddr,
		DialTimeout: 100 * time.Millisecond,
		MaxRetries:  0,
	})
	defer deadRedisClient.Close()

	primary := idempotency.NewRedisDeduplicator(deadRedisClient, time.Hour, "notif:test:")
	fallbackMem := idempotency.NewInMemoryDeduplicator(time.Hour, time.Minute)
	defer fallbackMem.Close()

	dedup := idempotency.NewFallbackDeduplicator(primary, fallbackMem, nil)
	defer dedup.Close()

	ctx := context.Background()
	eventID := "concurrent-offline-single-winner"
	concurrency := 100

	var processedCount int64
	var errorCount int64
	var wg sync.WaitGroup
	wg.Add(concurrency)

	startGate := make(chan struct{})

	for i := 0; i < concurrency; i++ {
		go func() {
			defer wg.Done()
			<-startGate // Synchronize all goroutines to attack at the same instant

			ok, err := dedup.ShouldProcess(ctx, eventID)
			if err != nil {
				atomic.AddInt64(&errorCount, 1)
				return
			}
			if ok {
				atomic.AddInt64(&processedCount, 1)
			}
		}()
	}

	// Release all 100 goroutines concurrently against dead redis
	close(startGate)
	wg.Wait()

	assert.Equal(t, int64(0), errorCount, "zero errors expected during concurrent fallback")
	assert.Equal(t, int64(1), processedCount, "exactly 1 goroutine must win and process the event")
}

func TestAdversarial_FallbackDeduplicator_EmptyEventID(t *testing.T) {
	deadAddr := getClosedTCPPort(t)
	deadRedisClient := redis.NewClient(&redis.Options{
		Addr:        deadAddr,
		DialTimeout: 50 * time.Millisecond,
		MaxRetries:  0,
	})
	defer deadRedisClient.Close()

	primary := idempotency.NewRedisDeduplicator(deadRedisClient, time.Hour, "notif:test:")
	fallbackMem := idempotency.NewInMemoryDeduplicator(time.Hour, time.Minute)
	defer fallbackMem.Close()

	dedup := idempotency.NewFallbackDeduplicator(primary, fallbackMem, nil)
	defer dedup.Close()

	// Empty event ID must return ErrEmptyEventID and false
	ok, err := dedup.ShouldProcess(context.Background(), "")
	assert.ErrorIs(t, err, idempotency.ErrEmptyEventID)
	assert.False(t, ok)
}

func TestAdversarial_FallbackDeduplicator_ContextCanceled(t *testing.T) {
	deadAddr := getClosedTCPPort(t)
	deadRedisClient := redis.NewClient(&redis.Options{
		Addr:        deadAddr,
		DialTimeout: 500 * time.Millisecond,
	})
	defer deadRedisClient.Close()

	primary := idempotency.NewRedisDeduplicator(deadRedisClient, time.Hour, "notif:test:")
	fallbackMem := idempotency.NewInMemoryDeduplicator(time.Hour, time.Minute)
	defer fallbackMem.Close()

	dedup := idempotency.NewFallbackDeduplicator(primary, fallbackMem, nil)
	defer dedup.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately

	ok, err := dedup.ShouldProcess(ctx, "evt-ctx-cancel")
	assert.Error(t, err)
	assert.False(t, ok)
}

func TestAdversarial_FallbackDeduplicator_UnconfiguredBothNil(t *testing.T) {
	dedup := idempotency.NewFallbackDeduplicator(nil, nil, nil)
	ok, err := dedup.ShouldProcess(context.Background(), "evt-none")
	assert.Error(t, err)
	assert.False(t, ok)
	assert.Contains(t, err.Error(), "no deduplicator configured")

	// Close on nil primary and fallback must not panic
	err = dedup.Close()
	assert.NoError(t, err)
}

func TestAdversarial_NewDeduplicatorFactory_OfflineDegradation(t *testing.T) {
	deadAddr := getClosedTCPPort(t)
	deadRedisClient := redis.NewClient(&redis.Options{
		Addr:        deadAddr,
		DialTimeout: 50 * time.Millisecond,
		MaxRetries:  0,
	})
	defer deadRedisClient.Close()

	// Factory with dead redis client must return a working FallbackDeduplicator
	dedup := idempotency.NewDeduplicator(deadRedisClient, 0, nil) // 0 ttl triggers default 24h
	defer dedup.Close()

	for i := 0; i < 5; i++ {
		eventID := fmt.Sprintf("factory-evt-%d", i)
		ok, err := dedup.ShouldProcess(context.Background(), eventID)
		require.NoError(t, err)
		assert.True(t, ok)

		// Duplicate check
		ok, err = dedup.ShouldProcess(context.Background(), eventID)
		require.NoError(t, err)
		assert.False(t, ok)
	}
}
