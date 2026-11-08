package idempotency_test

import (
	"context"
	"errors"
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

// mockRedisClient embeds redis.Cmdable and overrides SetNX and Close for unit tests.
type mockRedisClient struct {
	redis.Cmdable
	setNXFn func(ctx context.Context, key string, value interface{}, expiration time.Duration) *redis.BoolCmd
	delFn   func(ctx context.Context, keys ...string) *redis.IntCmd
	closeFn func() error
}

func (m *mockRedisClient) SetNX(ctx context.Context, key string, value interface{}, expiration time.Duration) *redis.BoolCmd {
	if m.setNXFn != nil {
		return m.setNXFn(ctx, key, value, expiration)
	}
	return redis.NewBoolResult(true, nil)
}

func (m *mockRedisClient) Del(ctx context.Context, keys ...string) *redis.IntCmd {
	if m.delFn != nil {
		return m.delFn(ctx, keys...)
	}
	return redis.NewIntResult(1, nil)
}

func (m *mockRedisClient) Close() error {
	if m.closeFn != nil {
		return m.closeFn()
	}
	return nil
}

func TestInMemoryDeduplicator_Basic(t *testing.T) {
	dedup := idempotency.NewInMemoryDeduplicator(10*time.Minute, 1*time.Minute)
	defer dedup.Close()

	ctx := context.Background()

	// First time seeing event-1
	shouldProcess, err := dedup.ShouldProcess(ctx, "event-1")
	require.NoError(t, err)
	assert.True(t, shouldProcess, "first attempt should be processed")

	// Second time seeing event-1 (duplicate)
	shouldProcess, err = dedup.ShouldProcess(ctx, "event-1")
	require.NoError(t, err)
	assert.False(t, shouldProcess, "second attempt should be detected as duplicate")

	// Seeing event-2
	shouldProcess, err = dedup.ShouldProcess(ctx, "event-2")
	require.NoError(t, err)
	assert.True(t, shouldProcess, "distinct event should be processed")
}

func TestInMemoryDeduplicator_Expiration(t *testing.T) {
	ttl := 50 * time.Millisecond
	dedup := idempotency.NewInMemoryDeduplicator(ttl, 20*time.Millisecond)
	defer dedup.Close()

	ctx := context.Background()

	// Initial process
	shouldProcess, err := dedup.ShouldProcess(ctx, "event-exp")
	require.NoError(t, err)
	assert.True(t, shouldProcess)

	// Immediate duplicate
	shouldProcess, err = dedup.ShouldProcess(ctx, "event-exp")
	require.NoError(t, err)
	assert.False(t, shouldProcess)

	// Wait for TTL expiration
	time.Sleep(70 * time.Millisecond)

	// Should process again after TTL expiration
	shouldProcess, err = dedup.ShouldProcess(ctx, "event-exp")
	require.NoError(t, err)
	assert.True(t, shouldProcess, "should process after TTL expired")
}

func TestInMemoryDeduplicator_EmptyID(t *testing.T) {
	dedup := idempotency.NewInMemoryDeduplicator(time.Minute, time.Minute)
	defer dedup.Close()

	shouldProcess, err := dedup.ShouldProcess(context.Background(), "")
	assert.ErrorIs(t, err, idempotency.ErrEmptyEventID)
	assert.False(t, shouldProcess)
}

func TestInMemoryDeduplicator_ContextCanceled(t *testing.T) {
	dedup := idempotency.NewInMemoryDeduplicator(time.Minute, time.Minute)
	defer dedup.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately

	shouldProcess, err := dedup.ShouldProcess(ctx, "event-ctx")
	assert.ErrorIs(t, err, context.Canceled)
	assert.False(t, shouldProcess)
}

func TestInMemoryDeduplicator_Concurrent(t *testing.T) {
	dedup := idempotency.NewInMemoryDeduplicator(time.Minute, time.Minute)
	defer dedup.Close()

	ctx := context.Background()
	eventID := "concurrent-evt-1"
	concurrency := 50

	var processedCount int64
	var wg sync.WaitGroup
	wg.Add(concurrency)

	for i := 0; i < concurrency; i++ {
		go func() {
			defer wg.Done()
			ok, err := dedup.ShouldProcess(ctx, eventID)
			if err == nil && ok {
				atomic.AddInt64(&processedCount, 1)
			}
		}()
	}

	wg.Wait()
	assert.Equal(t, int64(1), processedCount, "exactly one concurrent goroutine should process the event")
}

func TestInMemoryDeduplicator_BackgroundCleanup(t *testing.T) {
	// Fast TTL and cleanup tick
	dedup := idempotency.NewInMemoryDeduplicator(25*time.Millisecond, 15*time.Millisecond)

	ctx := context.Background()
	for i := 0; i < 5; i++ {
		_, _ = dedup.ShouldProcess(ctx, "temp-event")
	}

	time.Sleep(60 * time.Millisecond)

	// Verify Close shuts down cleanly
	err := dedup.Close()
	assert.NoError(t, err)
}

func TestRedisDeduplicator_SuccessAndDuplicate(t *testing.T) {
	seenKeys := make(map[string]bool)
	var mu sync.Mutex

	mockClient := &mockRedisClient{
		setNXFn: func(ctx context.Context, key string, value interface{}, expiration time.Duration) *redis.BoolCmd {
			mu.Lock()
			defer mu.Unlock()
			if seenKeys[key] {
				return redis.NewBoolResult(false, nil)
			}
			seenKeys[key] = true
			return redis.NewBoolResult(true, nil)
		},
	}

	dedup := idempotency.NewRedisDeduplicator(mockClient, 24*time.Hour, "notif:event:")
	ctx := context.Background()

	// First attempt
	ok, err := dedup.ShouldProcess(ctx, "evt-redis-1")
	require.NoError(t, err)
	assert.True(t, ok)

	// Second attempt (duplicate)
	ok, err = dedup.ShouldProcess(ctx, "evt-redis-1")
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestRedisDeduplicator_RedisError(t *testing.T) {
	mockClient := &mockRedisClient{
		setNXFn: func(ctx context.Context, key string, value interface{}, expiration time.Duration) *redis.BoolCmd {
			return redis.NewBoolResult(false, errors.New("connection refused"))
		},
	}

	dedup := idempotency.NewRedisDeduplicator(mockClient, 24*time.Hour, "notif:event:")
	ok, err := dedup.ShouldProcess(context.Background(), "evt-err")
	assert.Error(t, err)
	assert.False(t, ok)
	assert.Contains(t, err.Error(), "connection refused")
}

func TestFallbackDeduplicator_PrimaryHealthy(t *testing.T) {
	mockRedis := &mockRedisClient{
		setNXFn: func(ctx context.Context, key string, value interface{}, expiration time.Duration) *redis.BoolCmd {
			return redis.NewBoolResult(true, nil)
		},
	}
	redisDedup := idempotency.NewRedisDeduplicator(mockRedis, time.Hour, "notif:event:")
	memDedup := idempotency.NewInMemoryDeduplicator(time.Hour, time.Minute)
	defer memDedup.Close()

	fallback := idempotency.NewFallbackDeduplicator(redisDedup, memDedup, nil)
	ok, err := fallback.ShouldProcess(context.Background(), "evt-ok")
	require.NoError(t, err)
	assert.True(t, ok)
}

func TestFallbackDeduplicator_PrimaryFails_FallbackSucceeds(t *testing.T) {
	mockRedis := &mockRedisClient{
		setNXFn: func(ctx context.Context, key string, value interface{}, expiration time.Duration) *redis.BoolCmd {
			return redis.NewBoolResult(false, errors.New("redis timeout"))
		},
	}
	redisDedup := idempotency.NewRedisDeduplicator(mockRedis, time.Hour, "notif:event:")
	memDedup := idempotency.NewInMemoryDeduplicator(time.Hour, time.Minute)
	defer memDedup.Close()

	log := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{Level: "info", Stdout: false}))
	fallback := idempotency.NewFallbackDeduplicator(redisDedup, memDedup, log)

	ctx := context.Background()

	// First attempt: Redis fails, fallback records evt-fallback
	ok, err := fallback.ShouldProcess(ctx, "evt-fallback")
	require.NoError(t, err, "fallback should succeed transparently")
	assert.True(t, ok)

	// Second attempt: Redis fails, fallback detects duplicate
	ok, err = fallback.ShouldProcess(ctx, "evt-fallback")
	require.NoError(t, err)
	assert.False(t, ok, "fallback in-memory should detect duplicate")
}

func TestFallbackDeduplicator_PrimaryNil(t *testing.T) {
	memDedup := idempotency.NewInMemoryDeduplicator(time.Hour, time.Minute)
	defer memDedup.Close()

	fallback := idempotency.NewFallbackDeduplicator(nil, memDedup, nil)
	ok, err := fallback.ShouldProcess(context.Background(), "evt-direct")
	require.NoError(t, err)
	assert.True(t, ok)

	// Duplicate
	ok, err = fallback.ShouldProcess(context.Background(), "evt-direct")
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestNewDeduplicator_Factory(t *testing.T) {
	// 1. Factory with nil redis client -> returns InMemoryDeduplicator
	dedupNil := idempotency.NewDeduplicator(nil, 24*time.Hour, "", nil)
	defer dedupNil.Close()

	ok, err := dedupNil.ShouldProcess(context.Background(), "evt-factory-1")
	require.NoError(t, err)
	assert.True(t, ok)

	// 2. Factory with mock redis client -> returns FallbackDeduplicator using the configured prefix
	var gotKey string
	mockRedis := &mockRedisClient{
		setNXFn: func(ctx context.Context, key string, value interface{}, expiration time.Duration) *redis.BoolCmd {
			gotKey = key
			return redis.NewBoolResult(true, nil)
		},
	}
	dedupRedis := idempotency.NewDeduplicator(mockRedis, 24*time.Hour, "custom:prefix:", nil)
	defer dedupRedis.Close()

	ok, err = dedupRedis.ShouldProcess(context.Background(), "evt-factory-2")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "custom:prefix:evt-factory-2", gotKey)
}

func TestDeduplicator_Release_Mechanisms(t *testing.T) {
	ctx := context.Background()

	// 1. InMemoryDeduplicator Release
	memDedup := idempotency.NewInMemoryDeduplicator(time.Hour, time.Minute)
	defer memDedup.Close()

	ok, err := memDedup.ShouldProcess(ctx, "rel-event-1")
	require.NoError(t, err)
	assert.True(t, ok)

	// Second attempt without release is duplicate
	ok, err = memDedup.ShouldProcess(ctx, "rel-event-1")
	require.NoError(t, err)
	assert.False(t, ok)

	// Release allows re-processing
	err = memDedup.Release(ctx, "rel-event-1")
	require.NoError(t, err)

	ok, err = memDedup.ShouldProcess(ctx, "rel-event-1")
	require.NoError(t, err)
	assert.True(t, ok, "event should be processable after Release()")

	// Empty ID release error
	assert.ErrorIs(t, memDedup.Release(ctx, ""), idempotency.ErrEmptyEventID)

	// 2. RedisDeduplicator Release
	var deletedKey string
	mockRedis := &mockRedisClient{
		delFn: func(ctx context.Context, keys ...string) *redis.IntCmd {
			if len(keys) > 0 {
				deletedKey = keys[0]
			}
			return redis.NewIntResult(1, nil)
		},
	}
	redisDedup := idempotency.NewRedisDeduplicator(mockRedis, time.Hour, "notif:event:")
	err = redisDedup.Release(ctx, "redis-rel-1")
	require.NoError(t, err)
	assert.Equal(t, "notif:event:redis-rel-1", deletedKey)
	assert.ErrorIs(t, redisDedup.Release(ctx, ""), idempotency.ErrEmptyEventID)

	// 3. FallbackDeduplicator Release (clears both)
	fallback := idempotency.NewFallbackDeduplicator(redisDedup, memDedup, nil)
	err = fallback.Release(ctx, "rel-event-1")
	require.NoError(t, err)
	assert.Equal(t, "notif:event:rel-event-1", deletedKey)
}

// cmd/main.go passes a nil *redis.Client when Redis is disabled (the default).
func TestNewDeduplicator_TypedNilRedisClientUsesMemory(t *testing.T) {
	var client *redis.Client
	dedup := idempotency.NewDeduplicator(client, time.Hour, "", nil)
	ok, err := dedup.ShouldProcess(context.Background(), "evt-1")
	if err != nil || !ok {
		t.Fatalf("ShouldProcess = %v, %v", ok, err)
	}
	if ok, _ := dedup.ShouldProcess(context.Background(), "evt-1"); ok {
		t.Fatal("duplicate event was processed twice")
	}
}
