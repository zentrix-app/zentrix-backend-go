package testutil

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
)

// MockSubscriber provides a thread-safe implementation of messaging.Subscriber for tests.
type MockSubscriber struct {
	mu             sync.RWMutex
	topic          string
	groupID        string
	handler        messaging.Handler
	closed         bool
	subscribeErr   error
	deliveredCount int
}

// NewMockSubscriber initializes a new MockSubscriber.
func NewMockSubscriber() *MockSubscriber {
	return &MockSubscriber{}
}

// Subscribe registers the handler for topic and groupID.
func (m *MockSubscriber) Subscribe(ctx context.Context, topic string, groupID string, handler messaging.Handler) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return messaging.ErrSubscriberClosed
	}
	if m.subscribeErr != nil {
		return m.subscribeErr
	}

	m.topic = topic
	m.groupID = groupID
	m.handler = handler
	return nil
}

// Close marks the subscriber as closed.
func (m *MockSubscriber) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return nil
}

// Deliver dispatches a raw payload to the registered handler synchronously.
func (m *MockSubscriber) Deliver(ctx context.Context, key string, payload []byte) error {
	m.mu.RLock()
	handler := m.handler
	closed := m.closed
	m.mu.RUnlock()

	if closed {
		return messaging.ErrSubscriberClosed
	}
	if handler == nil {
		return errors.New("handler not registered on MockSubscriber")
	}

	m.mu.Lock()
	m.deliveredCount++
	m.mu.Unlock()

	return handler(ctx, key, payload)
}

// DeliverEvent serializes a NotificationEvent to JSON and delivers it to the handler.
func (m *MockSubscriber) DeliverEvent(ctx context.Context, event *contracts.NotificationEvent) error {
	if event == nil {
		return errors.New("event cannot be nil")
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("failed to marshal event for MockSubscriber: %w", err)
	}
	return m.Deliver(ctx, event.ID, payload)
}

// SetSubscribeError injects an error to be returned on Subscribe (simulating broker connection failure).
func (m *MockSubscriber) SetSubscribeError(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.subscribeErr = err
}

// ClearSubscribeError removes any injected subscribe error.
func (m *MockSubscriber) ClearSubscribeError() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.subscribeErr = nil
}

// DeliveredCount returns how many messages were successfully routed via Deliver.
func (m *MockSubscriber) DeliveredCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.deliveredCount
}

// IsSubscribed returns true if a handler is actively registered and subscriber is open.
func (m *MockSubscriber) IsSubscribed() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.handler != nil && !m.closed
}

// Topic returns the registered topic.
func (m *MockSubscriber) Topic() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.topic
}

// GroupID returns the registered consumer group ID.
func (m *MockSubscriber) GroupID() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.groupID
}

// Verify interface compliance at compile time.
var _ messaging.Subscriber = (*MockSubscriber)(nil)
