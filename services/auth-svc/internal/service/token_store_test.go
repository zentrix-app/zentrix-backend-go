package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

func TestInMemoryTokenStore(t *testing.T) {
	ctx := context.Background()
	store := NewInMemoryTokenStore()

	tok1 := "refresh-token-alpha"
	tok2 := "refresh-token-beta"

	// Initial state: not revoked
	revoked, err := store.IsRevoked(ctx, tok1)
	if err != nil || revoked {
		t.Fatalf("expected not revoked, got revoked=%v, err=%v", revoked, err)
	}

	// Revoke tok1 with positive TTL
	if err := store.Revoke(ctx, tok1, 1*time.Hour); err != nil {
		t.Fatalf("revoke failed: %v", err)
	}

	// Now tok1 must be revoked
	revoked, err = store.IsRevoked(ctx, tok1)
	if err != nil || !revoked {
		t.Fatalf("expected tok1 revoked, got revoked=%v, err=%v", revoked, err)
	}

	// tok2 must still not be revoked
	revoked, err = store.IsRevoked(ctx, tok2)
	if err != nil || revoked {
		t.Fatalf("expected tok2 not revoked, got revoked=%v, err=%v", revoked, err)
	}

	// Empty token is safe
	if err := store.Revoke(ctx, "", 0); err != nil {
		t.Errorf("expected no error for empty token, got %v", err)
	}
	revoked, err = store.IsRevoked(ctx, "")
	if err != nil || revoked {
		t.Errorf("empty token must never be revoked")
	}

	// Expiry check
	tokShort := "short-lived-token"
	if err := store.Revoke(ctx, tokShort, 10*time.Millisecond); err != nil {
		t.Fatalf("revoke failed: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	revoked, err = store.IsRevoked(ctx, tokShort)
	if err != nil || revoked {
		t.Fatalf("expected expired token to no longer be revoked, got %v", revoked)
	}
}

// mockRedisClient implements redis.Cmdable methods used by RedisTokenStore.
type mockRedisClient struct {
	redis.Cmdable
	data    map[string]string
	failErr error
}

func newMockRedis() *mockRedisClient {
	return &mockRedisClient{data: make(map[string]string)}
}

func (m *mockRedisClient) Set(ctx context.Context, key string, value interface{}, expiration time.Duration) *redis.StatusCmd {
	cmd := redis.NewStatusCmd(ctx)
	if m.failErr != nil {
		cmd.SetErr(m.failErr)
		return cmd
	}
	m.data[key] = "1"
	cmd.SetVal("OK")
	return cmd
}

func (m *mockRedisClient) Exists(ctx context.Context, keys ...string) *redis.IntCmd {
	cmd := redis.NewIntCmd(ctx)
	if m.failErr != nil {
		cmd.SetErr(m.failErr)
		return cmd
	}
	var count int64
	for _, k := range keys {
		if _, ok := m.data[k]; ok {
			count++
		}
	}
	cmd.SetVal(count)
	return cmd
}

func TestRedisTokenStore(t *testing.T) {
	ctx := context.Background()
	mock := newMockRedis()
	store := NewRedisTokenStore(mock, "custom:prefix:")

	tok := "test-redis-token"

	// Initially not revoked
	revoked, err := store.IsRevoked(ctx, tok)
	if err != nil || revoked {
		t.Fatalf("expected false, got revoked=%v, err=%v", revoked, err)
	}

	// Revoke
	if err := store.Revoke(ctx, tok, 10*time.Minute); err != nil {
		t.Fatalf("revoke failed: %v", err)
	}

	// Should exist with custom prefix
	expectedKey := "custom:prefix:" + HashToken(tok)
	if _, ok := mock.data[expectedKey]; !ok {
		t.Fatalf("expected key %s in redis", expectedKey)
	}

	// Now check
	revoked, err = store.IsRevoked(ctx, tok)
	if err != nil || !revoked {
		t.Fatalf("expected true, got %v", revoked)
	}

	// Nil client error handling
	nilStore := NewRedisTokenStore(nil)
	if err := nilStore.Revoke(ctx, tok, 0); err == nil {
		t.Errorf("expected error with nil client")
	}
	if _, err := nilStore.IsRevoked(ctx, tok); err == nil {
		t.Errorf("expected error with nil client")
	}
}

func TestFallbackTokenStore(t *testing.T) {
	ctx := context.Background()
	mock := newMockRedis()
	mem := NewInMemoryTokenStore()
	log := logger.NewNopLogger()
	store := NewFallbackTokenStore(NewRedisTokenStore(mock), mem, log)

	tok := "token-fallback"

	// Revoke writes to both
	if err := store.Revoke(ctx, tok, 1*time.Hour); err != nil {
		t.Fatalf("revoke failed: %v", err)
	}

	revoked, err := store.IsRevoked(ctx, tok)
	if err != nil || !revoked {
		t.Fatalf("expected revoked, got %v", revoked)
	}

	// Simulate Redis outage: should still report revoked from memory
	mock.failErr = errors.New("redis connection reset")
	revoked, err = store.IsRevoked(ctx, tok)
	if err != nil || !revoked {
		t.Fatalf("expected in-memory fallback to report revoked during redis outage, got %v, err=%v", revoked, err)
	}

	// Revoking while Redis is down succeeds via memory
	tok2 := "token-during-outage"
	if err := store.Revoke(ctx, tok2, 1*time.Hour); err != nil {
		t.Fatalf("expected successful revoke via memory, got %v", err)
	}
	revoked, err = store.IsRevoked(ctx, tok2)
	if err != nil || !revoked {
		t.Fatalf("expected tok2 to be revoked via memory fallback")
	}
}

func TestNewTokenStore_Factory(t *testing.T) {
	log := logger.NewNopLogger()

	// When redis client is nil, returns InMemoryTokenStore
	s1 := NewTokenStore(nil, log)
	if _, ok := s1.(*InMemoryTokenStore); !ok {
		t.Errorf("expected InMemoryTokenStore when client is nil, got %T", s1)
	}

	// When redis client is provided, returns FallbackTokenStore
	mock := newMockRedis()
	s2 := NewTokenStore(mock, log)
	if _, ok := s2.(*FallbackTokenStore); !ok {
		t.Errorf("expected FallbackTokenStore when client is provided, got %T", s2)
	}
}
