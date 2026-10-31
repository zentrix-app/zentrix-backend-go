package messaging

import (
	"context"
	"testing"
	"time"
)

func TestDefaultSubscriberConfig(t *testing.T) {
	cfg := DefaultSubscriberConfig()
	if cfg.MaxAttempts != DefaultMaxAttempts {
		t.Errorf("expected MaxAttempts %d, got %d", DefaultMaxAttempts, cfg.MaxAttempts)
	}
	if cfg.InitialBackoff != DefaultInitialBackoff {
		t.Errorf("expected InitialBackoff %v, got %v", DefaultInitialBackoff, cfg.InitialBackoff)
	}
	if cfg.MaxBackoff != DefaultMaxBackoff {
		t.Errorf("expected MaxBackoff %v, got %v", DefaultMaxBackoff, cfg.MaxBackoff)
	}
	if cfg.DLQSuffix != DefaultDLQSuffix {
		t.Errorf("expected DLQSuffix %s, got %s", DefaultDLQSuffix, cfg.DLQSuffix)
	}
}

func TestNewKafkaSubscriber_ConfigClamping(t *testing.T) {
	sDefault := NewKafkaSubscriber([]string{"localhost:9092"})
	if sDefault.cfg.InitialBackoff != DefaultInitialBackoff {
		t.Errorf("expected InitialBackoff %v, got %v", DefaultInitialBackoff, sDefault.cfg.InitialBackoff)
	}

	sCustom := NewKafkaSubscriber([]string{"localhost:9092"}, SubscriberConfig{
		InitialBackoff: -1 * time.Second,
		MaxBackoff:     100 * time.Millisecond,
		DLQSuffix:      "",
	})
	if sCustom.cfg.InitialBackoff != DefaultInitialBackoff {
		t.Errorf("expected InitialBackoff clamped to %v, got %v", DefaultInitialBackoff, sCustom.cfg.InitialBackoff)
	}
	if sCustom.cfg.MaxBackoff != sCustom.cfg.InitialBackoff {
		t.Errorf("expected MaxBackoff clamped to %v, got %v", sCustom.cfg.InitialBackoff, sCustom.cfg.MaxBackoff)
	}
	if sCustom.cfg.DLQSuffix != DefaultDLQSuffix {
		t.Errorf("expected DLQSuffix clamped to %s, got %s", DefaultDLQSuffix, sCustom.cfg.DLQSuffix)
	}
}

func TestKafkaSubscriber_SubscribeWhenClosed(t *testing.T) {
	s := NewKafkaSubscriber([]string{"localhost:9092"})
	if err := s.Close(); err != nil {
		t.Fatalf("close failed: %v", err)
	}

	err := s.Subscribe(context.Background(), "topic", "group", func(ctx context.Context, key string, payload []byte) error {
		return nil
	})
	if err != ErrSubscriberClosed {
		t.Fatalf("expected ErrSubscriberClosed, got %v", err)
	}
}

func TestKafkaSubscriber_CloseIdempotent(t *testing.T) {
	s := NewKafkaSubscriber([]string{"localhost:9092"})
	if err := s.Close(); err != nil {
		t.Fatalf("first close failed: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second close failed: %v", err)
	}
}

func TestKafkaSubscriber_SubscribeAndGracefulClose(t *testing.T) {
	s := NewKafkaSubscriber([]string{"localhost:9092"})

	ctx, cancel := context.WithCancel(context.Background())
	err := s.Subscribe(ctx, "test-topic", "test-group", func(ctx context.Context, key string, payload []byte) error {
		return nil
	})
	if err != nil {
		t.Fatalf("subscribe failed: %v", err)
	}

	cancel()

	if err := s.Close(); err != nil {
		t.Fatalf("close failed: %v", err)
	}
}
