package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

const (
	// DefaultTokenRevocationTTL is the default TTL for revoked refresh tokens (7 days).
	DefaultTokenRevocationTTL = 7 * 24 * time.Hour

	// DefaultTokenRevokePrefix is the Redis key prefix for revoked tokens.
	DefaultTokenRevokePrefix = "auth:revoked:"
)

// TokenStore manages revoked refresh tokens to enforce token rotation and allow explicit user logout.
type TokenStore interface {
	// Revoke marks a refresh token as revoked for the given TTL.
	Revoke(ctx context.Context, token string, ttl time.Duration) error
	// IsRevoked checks if a refresh token has been revoked.
	IsRevoked(ctx context.Context, token string) (bool, error)
}

// HashToken calculates the SHA-256 hex digest of a token string to avoid storing raw JWTs.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// InMemoryTokenStore provides an in-memory, thread-safe token revocation store.
type InMemoryTokenStore struct {
	mu     sync.RWMutex
	tokens map[string]time.Time
}

// NewInMemoryTokenStore creates a new in-memory token store.
func NewInMemoryTokenStore() *InMemoryTokenStore {
	return &InMemoryTokenStore{
		tokens: make(map[string]time.Time),
	}
}

// Revoke marks the token as revoked in memory until now + ttl.
func (s *InMemoryTokenStore) Revoke(ctx context.Context, token string, ttl time.Duration) error {
	if token == "" {
		return nil
	}
	if ttl <= 0 {
		ttl = DefaultTokenRevocationTTL
	}
	hash := HashToken(token)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens[hash] = time.Now().UTC().Add(ttl)
	return nil
}

// IsRevoked reports whether the token has been revoked and its TTL has not expired.
func (s *InMemoryTokenStore) IsRevoked(ctx context.Context, token string) (bool, error) {
	if token == "" {
		return false, nil
	}
	hash := HashToken(token)
	now := time.Now().UTC()

	s.mu.RLock()
	expiry, exists := s.tokens[hash]
	s.mu.RUnlock()

	if !exists {
		return false, nil
	}
	if now.After(expiry) {
		s.mu.Lock()
		delete(s.tokens, hash)
		s.mu.Unlock()
		return false, nil
	}
	return true, nil
}

// RedisTokenStore implements TokenStore backed by a Redis key-value store.
type RedisTokenStore struct {
	client redis.Cmdable
	prefix string
}

// NewRedisTokenStore creates a new RedisTokenStore.
func NewRedisTokenStore(client redis.Cmdable, prefix ...string) *RedisTokenStore {
	pfx := DefaultTokenRevokePrefix
	if len(prefix) > 0 && prefix[0] != "" {
		pfx = prefix[0]
	}
	return &RedisTokenStore{
		client: client,
		prefix: pfx,
	}
}

// Revoke sets a key in Redis with the given expiration.
func (s *RedisTokenStore) Revoke(ctx context.Context, token string, ttl time.Duration) error {
	if token == "" {
		return nil
	}
	if s.client == nil {
		return fmt.Errorf("redis client is nil")
	}
	if ttl <= 0 {
		ttl = DefaultTokenRevocationTTL
	}
	key := s.prefix + HashToken(token)
	return s.client.Set(ctx, key, "1", ttl).Err()
}

// IsRevoked checks if the token hash key exists in Redis.
func (s *RedisTokenStore) IsRevoked(ctx context.Context, token string) (bool, error) {
	if token == "" {
		return false, nil
	}
	if s.client == nil {
		return false, fmt.Errorf("redis client is nil")
	}
	key := s.prefix + HashToken(token)
	exists, err := s.client.Exists(ctx, key).Result()
	if err != nil {
		return false, err
	}
	return exists > 0, nil
}

// FallbackTokenStore tries Redis first and falls back to InMemory if Redis fails.
type FallbackTokenStore struct {
	redis  *RedisTokenStore
	mem    *InMemoryTokenStore
	logger logger.Logger
}

// NewFallbackTokenStore constructs a resilient token store with primary Redis and in-memory fallback.
func NewFallbackTokenStore(redisStore *RedisTokenStore, memStore *InMemoryTokenStore, log logger.Logger) *FallbackTokenStore {
	if memStore == nil {
		memStore = NewInMemoryTokenStore()
	}
	return &FallbackTokenStore{
		redis:  redisStore,
		mem:    memStore,
		logger: log,
	}
}

// Revoke writes to Redis and memory.
func (s *FallbackTokenStore) Revoke(ctx context.Context, token string, ttl time.Duration) error {
	_ = s.mem.Revoke(ctx, token, ttl)
	if s.redis != nil {
		if err := s.redis.Revoke(ctx, token, ttl); err != nil {
			if s.logger != nil {
				s.logger.Warn("redis token revoke failed, falling back to memory", logger.Error(err))
			}
			return nil
		}
	}
	return nil
}

// IsRevoked checks Redis and memory.
func (s *FallbackTokenStore) IsRevoked(ctx context.Context, token string) (bool, error) {
	if s.redis != nil {
		revoked, err := s.redis.IsRevoked(ctx, token)
		if err == nil {
			if revoked {
				return true, nil
			}
			return s.mem.IsRevoked(ctx, token)
		}
		if s.logger != nil {
			s.logger.Warn("redis is_revoked check failed, checking memory fallback", logger.Error(err))
		}
	}
	return s.mem.IsRevoked(ctx, token)
}

// NewTokenStore is a convenience factory returning FallbackTokenStore when client is available,
// or InMemoryTokenStore when client is nil.
func NewTokenStore(client redis.Cmdable, log logger.Logger) TokenStore {
	memStore := NewInMemoryTokenStore()
	if c, ok := client.(*redis.Client); client == nil || (ok && c == nil) {
		return memStore
	}
	redisStore := NewRedisTokenStore(client)
	return NewFallbackTokenStore(redisStore, memStore, log)
}
