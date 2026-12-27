package idempotency

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

var (
	// ErrEmptyEventID is returned when an empty event ID is provided to ShouldProcess.
	ErrEmptyEventID = errors.New("event id cannot be empty")
)

const (
	// DefaultTTL is the default event deduplication TTL (24 hours per R4).
	DefaultTTL = 24 * time.Hour

	// DefaultKeyPrefix is the Redis key prefix for notification event idempotency.
	DefaultKeyPrefix = "notif:event:"

	// DefaultCleanupInterval is the sweep interval for expired entries in InMemoryDeduplicator.
	DefaultCleanupInterval = 5 * time.Minute
)

// Deduplicator defines the contract for notification event deduplication.
type Deduplicator interface {
	// ShouldProcess checks if eventID has not been processed yet.
	// If it has not been processed, it atomically marks eventID as processed for the TTL duration and returns true.
	// If it has already been processed (duplicate), it returns false.
	// If an error occurs, it returns false and the error.
	ShouldProcess(ctx context.Context, eventID string) (bool, error)

	// Release releases or deletes the eventID claim, allowing it to be re-processed (e.g. if downstream dispatch failed).
	Release(ctx context.Context, eventID string) error

	// Close releases any resources held by the deduplicator.
	Close() error
}

// FallbackDeduplicator wraps a primary deduplicator (typically Redis) with an in-memory fallback.
// If the primary fails with an error or is unconfigured, it seamlessly delegates to the fallback.
type FallbackDeduplicator struct {
	primary  Deduplicator
	fallback Deduplicator
	logger   logger.Logger
}

// NewFallbackDeduplicator creates a new FallbackDeduplicator.
func NewFallbackDeduplicator(primary Deduplicator, fallback Deduplicator, log logger.Logger) *FallbackDeduplicator {
	return &FallbackDeduplicator{
		primary:  primary,
		fallback: fallback,
		logger:   log,
	}
}

// ShouldProcess attempts deduplication via primary, falling back to in-memory if primary fails.
func (f *FallbackDeduplicator) ShouldProcess(ctx context.Context, eventID string) (bool, error) {
	if f.primary != nil {
		shouldProcess, err := f.primary.ShouldProcess(ctx, eventID)
		if err == nil {
			return shouldProcess, nil
		}
		if f.logger != nil {
			f.logger.WithContext(ctx).Warn("primary deduplicator failed, falling back to in-memory deduplicator",
				logger.String("event_id", eventID),
				logger.Error(err),
			)
		}
	}

	if f.fallback != nil {
		return f.fallback.ShouldProcess(ctx, eventID)
	}

	return false, errors.New("no deduplicator configured")
}

// Release removes the eventID claim from both primary and fallback deduplicators.
func (f *FallbackDeduplicator) Release(ctx context.Context, eventID string) error {
	var firstErr error
	if f.primary != nil {
		if err := f.primary.Release(ctx, eventID); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if f.fallback != nil {
		if err := f.fallback.Release(ctx, eventID); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Close closes both primary and fallback deduplicators.
func (f *FallbackDeduplicator) Close() error {
	var firstErr error
	if f.primary != nil {
		if err := f.primary.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if f.fallback != nil {
		if err := f.fallback.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// NewDeduplicator is the top-level factory for dependency injection in cmd/main.go.
// When redisClient is nil, it directly returns an InMemoryDeduplicator.
// When redisClient is provided, it returns a FallbackDeduplicator with Redis as primary and Memory as fallback.
func NewDeduplicator(redisClient redis.Cmdable, ttl time.Duration, keyPrefix string, log logger.Logger) Deduplicator {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	memDedup := NewInMemoryDeduplicator(ttl, DefaultCleanupInterval)
	// A nil *redis.Client in the interface is not == nil; treat it as "Redis disabled".
	if c, ok := redisClient.(*redis.Client); redisClient == nil || (ok && c == nil) {
		return memDedup
	}
	redisDedup := NewRedisDeduplicator(redisClient, ttl, keyPrefix)
	return NewFallbackDeduplicator(redisDedup, memDedup, log)
}
