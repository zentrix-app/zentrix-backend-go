package messaging

import (
	"context"
	"log"
	"sync"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

// MemoryBus provides an in-memory channel-based publisher & subscriber for testing and local mode.
type MemoryBus struct {
	mu          sync.RWMutex
	subscribers map[string][]Handler
	logger      logger.Logger
	closed      bool
	wg          sync.WaitGroup
}

// NewMemoryBus creates a new in-memory message bus.
func NewMemoryBus(log ...logger.Logger) *MemoryBus {
	var l logger.Logger
	if len(log) > 0 {
		l = log[0]
	}
	return &MemoryBus{
		subscribers: make(map[string][]Handler),
		logger:      l,
	}
}

// Publish delivers the payload to all subscribers registered on topic.
func (m *MemoryBus) Publish(ctx context.Context, topic string, key string, payload []byte) error {
	m.mu.RLock()
	if m.closed {
		m.mu.RUnlock()
		return ErrPublisherClosed
	}
	subs := m.subscribers[topic]
	handlers := make([]Handler, len(subs))
	copy(handlers, subs)
	m.mu.RUnlock()

	// The publisher's ctx is often an HTTP request context that is cancelled as
	// soon as the response is written; handlers must outlive it.
	hctx := context.WithoutCancel(ctx)
	for _, h := range handlers {
		m.wg.Add(1)
		go func(fn Handler) {
			defer m.wg.Done()
			m.dispatch(hctx, topic, key, payload, fn)
		}(h)
	}
	return nil
}

// dispatch executes a handler with panic recovery and error logging.
func (m *MemoryBus) dispatch(ctx context.Context, topic string, key string, payload []byte, fn Handler) {
	defer func() {
		if r := recover(); r != nil {
			if m.logger != nil {
				m.logger.Error("messaging: memory bus handler panic",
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
			m.logger.Error("messaging: memory bus handler failed",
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
