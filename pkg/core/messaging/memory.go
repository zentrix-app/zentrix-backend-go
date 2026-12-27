package messaging

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

const (
	// DefaultHandlerTimeout bounds a single subscriber handler call in synchronous mode (Option 1-A).
	DefaultHandlerTimeout = 5 * time.Second
)

// MemoryBusOption configures MemoryBus.
type MemoryBusOption func(*MemoryBus)

// WithSyncDispatch enables or disables synchronous handler execution on Publish.
// When enabled, Publish waits for each subscriber and returns any handler errors.
func WithSyncDispatch(sync bool) MemoryBusOption {
	return func(m *MemoryBus) {
		m.syncDispatch = sync
	}
}

// WithHandlerTimeout overrides the per-handler timeout in synchronous dispatch mode.
func WithHandlerTimeout(timeout time.Duration) MemoryBusOption {
	return func(m *MemoryBus) {
		if timeout > 0 {
			m.handlerTimeout = timeout
		}
	}
}

// MemoryBus provides an in-memory channel-based publisher & subscriber for testing and local mode.
type MemoryBus struct {
	mu             sync.RWMutex
	subscribers    map[string][]Handler
	logger         logger.Logger
	closed         bool
	wg             sync.WaitGroup
	syncDispatch   bool
	handlerTimeout time.Duration
}

// NewMemoryBus creates a new in-memory message bus.
func NewMemoryBus(log ...logger.Logger) *MemoryBus {
	var l logger.Logger
	if len(log) > 0 {
		l = log[0]
	}
	return &MemoryBus{
		subscribers:    make(map[string][]Handler),
		logger:         l,
		handlerTimeout: DefaultHandlerTimeout,
	}
}

// WithOptions applies functional options to MemoryBus.
func (m *MemoryBus) WithOptions(opts ...MemoryBusOption) *MemoryBus {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, opt := range opts {
		opt(m)
	}
	return m
}

// Publish delivers the payload to all subscribers registered on topic.
// In synchronous mode (WithSyncDispatch(true)), handlers run sequentially within
// the configured handlerTimeout and any handler error is propagated back to the caller.
// A topic without subscribers returns ErrNoSubscriber in both modes.
func (m *MemoryBus) Publish(ctx context.Context, topic string, key string, payload []byte) error {
	m.mu.RLock()
	if m.closed {
		m.mu.RUnlock()
		return ErrPublisherClosed
	}
	subs := m.subscribers[topic]
	handlers := make([]Handler, len(subs))
	copy(handlers, subs)
	syncMode := m.syncDispatch
	timeout := m.handlerTimeout
	if timeout <= 0 {
		timeout = DefaultHandlerTimeout
	}
	m.mu.RUnlock()

	if len(handlers) == 0 {
		return fmt.Errorf("%w: %s", ErrNoSubscriber, topic)
	}

	// The publisher's ctx is often an HTTP request context that is cancelled as
	// soon as the response is written; handlers must outlive it.
	hctx := context.WithoutCancel(ctx)

	if syncMode {
		var errs []error
		for _, h := range handlers {
			if err := m.dispatchSync(hctx, topic, key, payload, h, timeout); err != nil {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}

	for _, h := range handlers {
		m.wg.Add(1)
		go func(fn Handler) {
			defer m.wg.Done()
			m.dispatch(hctx, topic, key, payload, fn)
		}(h)
	}
	return nil
}

// dispatchSync executes a handler synchronously within the given timeout with panic recovery.
func (m *MemoryBus) dispatchSync(ctx context.Context, topic, key string, payload []byte, fn Handler, timeout time.Duration) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("messaging: panic in handler for topic %s: %v", topic, r)
			if m.logger != nil {
				m.logger.WithContext(ctx).Error("messaging: memory bus handler panic",
					logger.String("topic", topic),
					logger.Any("panic", r),
				)
			} else {
				log.Printf("messaging: memory bus handler panic topic=%s: %v", topic, r)
			}
		}
	}()

	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if handlerErr := fn(callCtx, key, payload); handlerErr != nil {
		if m.logger != nil {
			m.logger.WithContext(ctx).Error("messaging: memory bus handler failed",
				logger.String("topic", topic),
				logger.Error(handlerErr),
			)
		} else {
			log.Printf("messaging: memory bus handler failed topic=%s: %v", topic, handlerErr)
		}
		return handlerErr
	}
	return nil
}

// dispatch executes a handler with panic recovery and error logging.
func (m *MemoryBus) dispatch(ctx context.Context, topic string, key string, payload []byte, fn Handler) {
	defer func() {
		if r := recover(); r != nil {
			if m.logger != nil {
				m.logger.WithContext(ctx).Error("messaging: memory bus handler panic",
					logger.String("topic", topic),
					logger.Any("panic", r),
				)
			} else {
				log.Printf("messaging: memory bus handler panic topic=%s: %v", topic, r)
			}
		}
	}()
	if err := fn(ctx, key, payload); err != nil {
		if m.logger != nil {
			m.logger.WithContext(ctx).Error("messaging: memory bus handler failed",
				logger.String("topic", topic),
				logger.Error(err),
			)
		} else {
			log.Printf("messaging: memory bus handler failed topic=%s: %v", topic, err)
		}
	}
}

// Subscribe registers a handler for messages published to topic.
func (m *MemoryBus) Subscribe(ctx context.Context, topic string, groupID string, handler Handler) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrSubscriberClosed
	}
	m.subscribers[topic] = append(m.subscribers[topic], handler)
	return nil
}

// Close clears all subscribers and marks the bus closed, waiting for active handlers to drain.
func (m *MemoryBus) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	m.subscribers = make(map[string][]Handler)
	m.mu.Unlock()
	m.wg.Wait()
	return nil
}
