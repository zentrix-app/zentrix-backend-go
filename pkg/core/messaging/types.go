package messaging

import (
	"context"
	"errors"
)

var (
	// ErrSubscriberClosed is returned when attempting an operation on a closed subscriber.
	ErrSubscriberClosed = errors.New("messaging: subscriber is closed")
	// ErrPublisherClosed is returned when attempting an operation on a closed publisher.
	ErrPublisherClosed = errors.New("messaging: publisher is closed")
	// ErrNoSubscriber is returned when nobody listens on the topic, so an outbox keeps the event instead of losing it.
	ErrNoSubscriber = errors.New("messaging: topic has no subscriber")
)

// Publisher publishes integration events to a message broker.
type Publisher interface {
	Publish(ctx context.Context, topic string, key string, payload []byte) error
	Close() error
}

// Handler defines a callback for consumed messages.
//
// Returning nil commits the message. Returning an error makes the subscriber
// retry the same message with backoff; it is never skipped silently. Handlers
// must therefore be idempotent, and should return nil for messages that can
// never succeed (e.g. malformed payloads) after logging them.
type Handler func(ctx context.Context, key string, payload []byte) error

// Subscriber subscribes to topics from a message broker.
type Subscriber interface {
	Subscribe(ctx context.Context, topic string, groupID string, handler Handler) error
	Close() error
}
