//go:build pgintegration

package service

import (
	"context"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

// Run against a throwaway Redis: AUTH_REDIS_TEST_ADDR=127.0.0.1:... go test -tags pgintegration ./internal/service/
func TestRedis_AttemptsAreSharedBetweenServers(t *testing.T) {
	addr := os.Getenv("AUTH_REDIS_TEST_ADDR")
	if addr == "" {
		t.Skip("AUTH_REDIS_TEST_ADDR not set")
	}
	server := func() TokenStore {
		c := redis.NewClient(&redis.Options{Addr: addr})
		t.Cleanup(func() { _ = c.Close() })
		return NewTokenStore(c, logger.NewNopLogger())
	}
	a, b := server(), server()
	checkAttempts(t, a)

	key := "shared" + time.Now().String()
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for i := range 300 {
		wg.Go(func() {
			wait, err := []TokenStore{a, b}[i%2].ReserveAttempt(context.Background(), key, adminMaxFailedAttempts, time.Minute)
			if err != nil {
				t.Error(err)
			} else if wait == 0 {
				allowed.Add(1)
			}
		})
	}
	wg.Wait()
	if allowed.Load() != adminMaxFailedAttempts {
		t.Fatalf("%d attempts allowed across two servers", allowed.Load())
	}
}
