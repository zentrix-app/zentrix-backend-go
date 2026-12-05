package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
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

	revoked, err := store.IsRevoked(ctx, tok1)
	if err != nil || revoked {
		t.Fatalf("expected not revoked, got revoked=%v, err=%v", revoked, err)
	}

	if err := store.Revoke(ctx, tok1, 1*time.Hour); err != nil {
		t.Fatalf("revoke failed: %v", err)
	}

	revoked, err = store.IsRevoked(ctx, tok1)
	if err != nil || !revoked {
		t.Fatalf("expected tok1 revoked, got revoked=%v, err=%v", revoked, err)
	}

	revoked, err = store.IsRevoked(ctx, tok2)
	if err != nil || revoked {
		t.Fatalf("expected tok2 not revoked, got revoked=%v, err=%v", revoked, err)
	}

	if err := store.Revoke(ctx, "", 0); err != nil {
		t.Errorf("expected no error for empty token, got %v", err)
	}
	revoked, err = store.IsRevoked(ctx, "")
	if err != nil || revoked {
		t.Errorf("empty token must never be revoked")
	}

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

func (m *mockRedisClient) SetNX(ctx context.Context, key string, value interface{}, expiration time.Duration) *redis.BoolCmd {
	cmd := redis.NewBoolCmd(ctx)
	if m.failErr != nil {
		cmd.SetErr(m.failErr)
		return cmd
	}
	if _, ok := m.data[key]; ok {
		cmd.SetVal(false)
		return cmd
	}
	m.data[key] = "1"
	cmd.SetVal(true)
	return cmd
}

func TestTokenStoreClaim(t *testing.T) {
	ctx := context.Background()
	stores := map[string]TokenStore{
		"memory":   NewInMemoryTokenStore(),
		"redis":    NewRedisTokenStore(newMockRedis()),
		"fallback": NewFallbackTokenStore(NewRedisTokenStore(newMockRedis()), nil, logger.NewNopLogger()),
	}
	for name, store := range stores {
		t.Run(name, func(t *testing.T) {
			if ok, err := store.Claim(ctx, "jti-1", time.Hour); err != nil || !ok {
				t.Fatalf("first claim = %v, %v", ok, err)
			}
			if ok, err := store.Claim(ctx, "jti-1", time.Hour); err != nil || ok {
				t.Fatalf("second claim = %v, %v", ok, err)
			}
			if revoked, err := store.IsRevoked(ctx, "jti-1"); err != nil || !revoked {
				t.Fatalf("claimed key must read as revoked, got %v, %v", revoked, err)
			}
			_ = store.Revoke(ctx, "jti-2", time.Hour)
			if ok, _ := store.Claim(ctx, "jti-2", time.Hour); ok {
				t.Fatal("revoked key must not be claimable")
			}
		})
	}
}

func TestInMemoryTokenStore_ConcurrentClaim(t *testing.T) {
	store := NewInMemoryTokenStore()
	var wg sync.WaitGroup
	var wins atomic.Int32
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, _ := store.Claim(context.Background(), "jti", time.Hour); ok {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("expected one winner, got %d", wins.Load())
	}
}

func TestRedisTokenStore(t *testing.T) {
	ctx := context.Background()
	mock := newMockRedis()
	store := NewRedisTokenStore(mock, "custom:prefix:")

	tok := "test-redis-token"

	revoked, err := store.IsRevoked(ctx, tok)
	if err != nil || revoked {
		t.Fatalf("expected false, got revoked=%v, err=%v", revoked, err)
	}

	if err := store.Revoke(ctx, tok, 10*time.Minute); err != nil {
		t.Fatalf("revoke failed: %v", err)
	}

	expectedKey := "custom:prefix:" + HashToken(tok)
	if _, ok := mock.data[expectedKey]; !ok {
		t.Fatalf("expected key %s in redis", expectedKey)
	}

	revoked, err = store.IsRevoked(ctx, tok)
	if err != nil || !revoked {
		t.Fatalf("expected true, got %v", revoked)
	}

	nilStore := NewRedisTokenStore(nil)
	if err := nilStore.Revoke(ctx, tok, 0); err == nil {
		t.Errorf("expected error with nil client")
	}
	if _, err := nilStore.IsRevoked(ctx, tok); err == nil {
		t.Errorf("expected error with nil client")
	}
}

func TestFallbackTokenStore_FailsClosed(t *testing.T) {
	ctx := context.Background()
	mock := newMockRedis()
	store := NewFallbackTokenStore(NewRedisTokenStore(mock), NewInMemoryTokenStore(), logger.NewNopLogger())

	tok := "token-fallback"
	if err := store.Revoke(ctx, tok, time.Hour); err != nil {
		t.Fatalf("revoke failed: %v", err)
	}
	if revoked, err := store.IsRevoked(ctx, tok); err != nil || !revoked {
		t.Fatalf("expected revoked, got %v, %v", revoked, err)
	}

	mock.failErr = errors.New("redis connection reset")
	// A local hit is still trusted during an outage.
	if revoked, err := store.IsRevoked(ctx, tok); err != nil || !revoked {
		t.Fatalf("expected cached revocation, got %v, %v", revoked, err)
	}
	if _, err := store.IsRevoked(ctx, "unknown-token"); err == nil {
		t.Fatal("expected redis error for an unknown key during outage")
	}
	if err := store.Revoke(ctx, "token-during-outage", time.Hour); err == nil {
		t.Fatal("expected revoke to report the redis failure")
	}
	if ok, err := store.Claim(ctx, "jti-during-outage", time.Hour); err == nil || ok {
		t.Fatalf("expected claim to fail closed, got %v, %v", ok, err)
	}
}

func TestNewTokenStore_Factory(t *testing.T) {
	log := logger.NewNopLogger()

	s1 := NewTokenStore(nil, log)
	if _, ok := s1.(*InMemoryTokenStore); !ok {
		t.Errorf("expected InMemoryTokenStore when client is nil, got %T", s1)
	}

	mock := newMockRedis()
	s2 := NewTokenStore(mock, log)
	if _, ok := s2.(*FallbackTokenStore); !ok {
		t.Errorf("expected FallbackTokenStore when client is provided, got %T", s2)
	}
}
