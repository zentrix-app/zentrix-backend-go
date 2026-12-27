package messaging

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestMemoryBus_PublishAndSubscribe(t *testing.T) {
	bus := NewMemoryBus()
	received := make(chan string, 1)

	err := bus.Subscribe(context.Background(), "user-events", "group-1", func(ctx context.Context, key string, payload []byte) error {
		received <- fmt.Sprintf("%s:%s", key, string(payload))
		return nil
	})
	if err != nil {
		t.Fatalf("subscribe failed: %v", err)
	}

	err = bus.Publish(context.Background(), "user-events", "user-123", []byte("registered"))
	if err != nil {
		t.Fatalf("publish failed: %v", err)
	}

	select {
	case msg := <-received:
		if msg != "user-123:registered" {
			t.Errorf("expected user-123:registered, got %s", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for message")
	}
}

func TestMemoryBus_HandlerOutlivesPublisherContext(t *testing.T) {
	bus := NewMemoryBus()
	got := make(chan error, 1)
	_ = bus.Subscribe(context.Background(), "t", "g", func(ctx context.Context, key string, payload []byte) error {
		time.Sleep(10 * time.Millisecond)
		got <- ctx.Err()
		return nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	_ = bus.Publish(ctx, "t", "k", []byte("v"))
	cancel() // e.g. the HTTP request finished

	select {
	case err := <-got:
		if err != nil {
			t.Fatalf("handler ctx cancelled with publisher: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("handler not called")
	}
}

func TestMemoryBus_WithLogger(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	log := logger.NewZapLogger(zap.New(core))
	bus := NewMemoryBus(log)

	done := make(chan struct{})
	_ = bus.Subscribe(context.Background(), "t", "g", func(ctx context.Context, key string, payload []byte) error {
		defer close(done)
		return errors.New("handler failed")
	})
	_ = bus.Publish(context.Background(), "t", "k", []byte("v"))
	<-done
	time.Sleep(10 * time.Millisecond)
	if logs.FilterMessage("messaging: memory bus handler failed").Len() != 1 {
		t.Fatal("expected 1 memory bus handler failure logged")
	}
}

func TestMemoryBus_HandlerPanicLogged(t *testing.T) {
	core, logs := observer.New(zap.ErrorLevel)
	log := logger.NewZapLogger(zap.New(core))
	bus := NewMemoryBus(log)

	done := make(chan struct{})
	_ = bus.Subscribe(context.Background(), "t-panic", "g", func(ctx context.Context, key string, payload []byte) error {
		defer close(done)
		panic("panic in handler")
	})

	_ = bus.Publish(context.Background(), "t-panic", "k", []byte("v"))
	<-done
	time.Sleep(10 * time.Millisecond)
	if logs.FilterMessage("messaging: memory bus handler panic").Len() != 1 {
		t.Fatal("expected 1 memory bus handler panic logged")
	}
}

func TestMemoryBus_StandardLogFallback(t *testing.T) {
	// Logger is nil, check panic and error recovery fallback
	bus := NewMemoryBus()

	done := make(chan struct{})
	_ = bus.Subscribe(context.Background(), "t-fallback", "g", func(ctx context.Context, key string, payload []byte) error {
		defer close(done)
		panic("fallback panic")
	})

	_ = bus.Publish(context.Background(), "t-fallback", "k", []byte("v"))
	<-done
	time.Sleep(10 * time.Millisecond)
}

func TestMemoryBus_Closed(t *testing.T) {
	bus := NewMemoryBus()
	if err := bus.Close(); err != nil {
		t.Fatalf("close failed: %v", err)
	}

	err := bus.Publish(context.Background(), "topic", "k", []byte("v"))
	if err != ErrPublisherClosed {
		t.Errorf("expected ErrPublisherClosed, got %v", err)
	}

	err = bus.Subscribe(context.Background(), "topic", "g", func(ctx context.Context, key string, payload []byte) error {
		return nil
	})
	if err != ErrSubscriberClosed {
		t.Errorf("expected ErrSubscriberClosed, got %v", err)
	}
}

func TestMemoryBus_PublishWithoutSubscriberFails(t *testing.T) {
	for _, sync := range []bool{true, false} {
		bus := NewMemoryBus().WithOptions(WithSyncDispatch(sync))
		_ = bus.Subscribe(context.Background(), "other", "g", func(context.Context, string, []byte) error { return nil })
		if err := bus.Publish(context.Background(), "t", "k", []byte("v")); !errors.Is(err, ErrNoSubscriber) {
			t.Errorf("sync=%v: got %v, want ErrNoSubscriber", sync, err)
		}
	}
}

func TestMemoryBus_ConcurrentPublishAndSubscribe(t *testing.T) {
	bus := NewMemoryBus()
	var wg sync.WaitGroup
	var handledCount atomic.Int64

	for i := range 20 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			_ = bus.Subscribe(context.Background(), "concurrent-topic", fmt.Sprintf("group-%d", id), func(ctx context.Context, key string, payload []byte) error {
				handledCount.Add(1)
				return nil
			})
		}(i)
	}

	for i := range 20 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			_ = bus.Publish(context.Background(), "concurrent-topic", fmt.Sprintf("key-%d", id), []byte("val"))
		}(i)
	}

	wg.Wait()
}

func TestMemoryBus_SyncDispatch_Success(t *testing.T) {
	bus := NewMemoryBus().WithOptions(WithSyncDispatch(true))
	called := false

	err := bus.Subscribe(context.Background(), "sync-topic", "g", func(ctx context.Context, key string, payload []byte) error {
		called = true
		if key != "key-1" || string(payload) != "hello" {
			t.Errorf("unexpected key/payload: %s/%s", key, string(payload))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("subscribe failed: %v", err)
	}

	err = bus.Publish(context.Background(), "sync-topic", "key-1", []byte("hello"))
	if err != nil {
		t.Fatalf("publish failed: %v", err)
	}
	if !called {
		t.Fatal("expected handler to be called synchronously")
	}
}

func TestMemoryBus_SyncDispatch_PropagatesError(t *testing.T) {
	bus := NewMemoryBus().WithOptions(WithSyncDispatch(true))
	expectedErr := errors.New("db connection failure")

	_ = bus.Subscribe(context.Background(), "fail-topic", "g", func(ctx context.Context, key string, payload []byte) error {
		return expectedErr
	})

	err := bus.Publish(context.Background(), "fail-topic", "key-fail", []byte("data"))
	if err == nil {
		t.Fatal("expected error to propagate back to publisher, got nil")
	}
	if !errors.Is(err, expectedErr) {
		t.Fatalf("expected error %v, got %v", expectedErr, err)
	}
}

func TestMemoryBus_SyncDispatch_PerHandlerTimeout(t *testing.T) {
	bus := NewMemoryBus().WithOptions(
		WithSyncDispatch(true),
		WithHandlerTimeout(20*time.Millisecond),
	)

	_ = bus.Subscribe(context.Background(), "timeout-topic", "g", func(ctx context.Context, key string, payload []byte) error {
		select {
		case <-time.After(100 * time.Millisecond):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})

	err := bus.Publish(context.Background(), "timeout-topic", "key-slow", []byte("data"))
	if err == nil {
		t.Fatal("expected timeout error, got nil")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
}

func TestMemoryBus_SyncDispatch_RecoversPanic(t *testing.T) {
	bus := NewMemoryBus().WithOptions(WithSyncDispatch(true))

	_ = bus.Subscribe(context.Background(), "panic-topic", "g", func(ctx context.Context, key string, payload []byte) error {
		panic("unexpected nil pointer")
	})

	err := bus.Publish(context.Background(), "panic-topic", "key-panic", []byte("data"))
	if err == nil {
		t.Fatal("expected error after panic, got nil")
	}
	if !strings.Contains(err.Error(), "panic in handler") {
		t.Fatalf("expected panic error message, got %v", err)
	}
}
