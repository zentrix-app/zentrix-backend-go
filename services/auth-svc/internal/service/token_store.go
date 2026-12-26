package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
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

	attemptPrefix = "auth:attempts:"
	// maxTrackedAttempts is when the in-memory store drops expired counters.
	maxTrackedAttempts = 1000
)

// TokenStore records used or revoked one-time keys (refresh token jti values, TOTP steps) and counts admin attempts.
type TokenStore interface {
	// Revoke marks a key as revoked for the given TTL.
	Revoke(ctx context.Context, key string, ttl time.Duration) error
	// IsRevoked checks if a key has been revoked.
	IsRevoked(ctx context.Context, key string) (bool, error)
	// Claim atomically revokes key and reports whether this call was the first to do so.
	Claim(ctx context.Context, key string, ttl time.Duration) (bool, error)

	// ReserveAttempt atomically counts one attempt, or returns a positive wait when limit is already reached.
	ReserveAttempt(ctx context.Context, key string, limit int, window time.Duration) (retryAfter time.Duration, err error)
	// ReleaseAttempt gives one attempt back.
	ReleaseAttempt(ctx context.Context, key string) error
	// ClearAttempts forgets every attempt of key.
	ClearAttempts(ctx context.Context, key string) error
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
	tries  map[string]attemptCount
}

type attemptCount struct {
	n       int
	expires time.Time
}

// NewInMemoryTokenStore creates a new in-memory token store.
func NewInMemoryTokenStore() *InMemoryTokenStore {
	return &InMemoryTokenStore{
		tokens: make(map[string]time.Time),
		tries:  make(map[string]attemptCount),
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

// Claim revokes the token unless it is already revoked, under one lock.
func (s *InMemoryTokenStore) Claim(ctx context.Context, token string, ttl time.Duration) (bool, error) {
	if token == "" {
		return false, nil
	}
	if ttl <= 0 {
		ttl = DefaultTokenRevocationTTL
	}
	hash := HashToken(token)
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	if expiry, exists := s.tokens[hash]; exists && now.Before(expiry) {
		return false, nil
	}
	s.tokens[hash] = now.Add(ttl)
	return true, nil
}

// ReserveAttempt counts the attempt under one lock.
func (s *InMemoryTokenStore) ReserveAttempt(_ context.Context, key string, limit int, window time.Duration) (time.Duration, error) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.tries) > maxTrackedAttempts {
		maps.DeleteFunc(s.tries, func(_ string, a attemptCount) bool { return !now.Before(a.expires) })
	}
	a := s.tries[key]
	if !now.Before(a.expires) {
		a.n = 0
	}
	if a.n >= limit {
		return a.expires.Sub(now), nil
	}
	s.tries[key] = attemptCount{n: a.n + 1, expires: now.Add(window)}
	return 0, nil
}

func (s *InMemoryTokenStore) ReleaseAttempt(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a, ok := s.tries[key]; ok && a.n > 0 {
		a.n--
		s.tries[key] = a
	}
	return nil
}

func (s *InMemoryTokenStore) ClearAttempts(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tries, key)
	return nil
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

// Claim uses SET NX so only one caller can win the key.
func (s *RedisTokenStore) Claim(ctx context.Context, token string, ttl time.Duration) (bool, error) {
	if token == "" {
		return false, nil
	}
	if s.client == nil {
		return false, fmt.Errorf("redis client is nil")
	}
	if ttl <= 0 {
		ttl = DefaultTokenRevocationTTL
	}
	key := s.prefix + HashToken(token)
	return s.client.SetNX(ctx, key, "1", ttl).Result()
}

// reserveScript returns 0 after counting the attempt, or the milliseconds to wait.
var reserveScript = redis.NewScript(`
if tonumber(redis.call('GET', KEYS[1]) or '0') >= tonumber(ARGV[1]) then
	return math.max(redis.call('PTTL', KEYS[1]), 1)
end
redis.call('INCR', KEYS[1])
redis.call('PEXPIRE', KEYS[1], ARGV[2])
return 0`)

var releaseScript = redis.NewScript(`
if tonumber(redis.call('GET', KEYS[1]) or '0') > 0 then
	redis.call('DECR', KEYS[1])
end
return 0`)

func attemptKey(key string) string { return attemptPrefix + HashToken(key) }

// ReserveAttempt runs as one script, so every server shares the same count.
func (s *RedisTokenStore) ReserveAttempt(ctx context.Context, key string, limit int, window time.Duration) (time.Duration, error) {
	if s.client == nil {
		return 0, fmt.Errorf("redis client is nil")
	}
	ms, err := reserveScript.Run(ctx, s.client, []string{attemptKey(key)}, limit, window.Milliseconds()).Int64()
	return time.Duration(ms) * time.Millisecond, err
}

func (s *RedisTokenStore) ReleaseAttempt(ctx context.Context, key string) error {
	if s.client == nil {
		return fmt.Errorf("redis client is nil")
	}
	return releaseScript.Run(ctx, s.client, []string{attemptKey(key)}).Err()
}

func (s *RedisTokenStore) ClearAttempts(ctx context.Context, key string) error {
	if s.client == nil {
		return fmt.Errorf("redis client is nil")
	}
	return s.client.Del(ctx, attemptKey(key)).Err()
}

// FallbackTokenStore treats Redis as the source of truth and fails closed on Redis errors.
type FallbackTokenStore struct {
	redis  *RedisTokenStore
	mem    *InMemoryTokenStore
	logger logger.Logger
}

// NewFallbackTokenStore constructs a Redis-backed token store with an in-memory cache.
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

// Revoke writes to memory and Redis and returns the Redis error, if any.
func (s *FallbackTokenStore) Revoke(ctx context.Context, token string, ttl time.Duration) error {
	_ = s.mem.Revoke(ctx, token, ttl)
	if s.redis == nil {
		return nil
	}
	if err := s.redis.Revoke(ctx, token, ttl); err != nil {
		s.warn(ctx, "redis token revoke failed", err)
		return err
	}
	return nil
}

// IsRevoked trusts a local hit, otherwise asks Redis and returns its error.
func (s *FallbackTokenStore) IsRevoked(ctx context.Context, token string) (bool, error) {
	if revoked, _ := s.mem.IsRevoked(ctx, token); revoked {
		return true, nil
	}
	if s.redis == nil {
		return false, nil
	}
	revoked, err := s.redis.IsRevoked(ctx, token)
	if err != nil {
		s.warn(ctx, "redis is_revoked check failed", err)
		return false, err
	}
	return revoked, nil
}

// Claim is decided by Redis; memory only caches the outcome.
func (s *FallbackTokenStore) Claim(ctx context.Context, token string, ttl time.Duration) (bool, error) {
	if s.redis == nil {
		return s.mem.Claim(ctx, token, ttl)
	}
	if revoked, _ := s.mem.IsRevoked(ctx, token); revoked {
		return false, nil
	}
	claimed, err := s.redis.Claim(ctx, token, ttl)
	if err != nil {
		s.warn(ctx, "redis token claim failed", err)
		return false, err
	}
	_ = s.mem.Revoke(ctx, token, ttl)
	return claimed, nil
}

// ReserveAttempt never falls back to memory: a per-server count would weaken the limit.
func (s *FallbackTokenStore) ReserveAttempt(ctx context.Context, key string, limit int, window time.Duration) (time.Duration, error) {
	if s.redis == nil {
		return s.mem.ReserveAttempt(ctx, key, limit, window)
	}
	return s.redis.ReserveAttempt(ctx, key, limit, window)
}

func (s *FallbackTokenStore) ReleaseAttempt(ctx context.Context, key string) error {
	if s.redis == nil {
		return s.mem.ReleaseAttempt(ctx, key)
	}
	return s.redis.ReleaseAttempt(ctx, key)
}

func (s *FallbackTokenStore) ClearAttempts(ctx context.Context, key string) error {
	if s.redis == nil {
		return s.mem.ClearAttempts(ctx, key)
	}
	return s.redis.ClearAttempts(ctx, key)
}

func (s *FallbackTokenStore) warn(ctx context.Context, msg string, err error) {
	if s.logger != nil {
		s.logger.WithContext(ctx).Warn(msg, logger.Error(err))
	}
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
