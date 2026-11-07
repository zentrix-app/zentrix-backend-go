package idempotency

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/redis/go-redis/v9"
)

// RedisDeduplicator implements Deduplicator using Redis SETNX with key pattern notif:event:{id}.
type RedisDeduplicator struct {
	client redis.Cmdable
	ttl    time.Duration
	prefix string
}

// NewRedisDeduplicator creates a new RedisDeduplicator.
func NewRedisDeduplicator(client redis.Cmdable, ttl time.Duration, prefix string) *RedisDeduplicator {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	if prefix == "" {
		prefix = DefaultKeyPrefix
	}
	return &RedisDeduplicator{
		client: client,
		ttl:    ttl,
		prefix: prefix,
	}
}

// ShouldProcess uses Redis SETNX to atomically claim the eventID.
// Returns true if eventID was successfully set (first time seen), false if already exists (duplicate).
func (r *RedisDeduplicator) ShouldProcess(ctx context.Context, eventID string) (bool, error) {
	if eventID == "" {
		return false, ErrEmptyEventID
	}
	if r.client == nil {
		return false, fmt.Errorf("redis client is nil")
	}

	key := r.prefix + eventID
	ok, err := r.client.SetNX(ctx, key, "1", r.ttl).Result()
	if err != nil {
		return false, fmt.Errorf("redis SETNX failed for key %s: %w", key, err)
	}

	return ok, nil
}

// Release deletes the eventID key from Redis, allowing re-processing.
func (r *RedisDeduplicator) Release(ctx context.Context, eventID string) error {
	if eventID == "" {
		return ErrEmptyEventID
	}
	if r.client == nil {
		return fmt.Errorf("redis client is nil")
	}

	key := r.prefix + eventID
	return r.client.Del(ctx, key).Err()
}

// Close closes the underlying Redis client if it implements io.Closer.
func (r *RedisDeduplicator) Close() error {
	if closer, ok := r.client.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}
