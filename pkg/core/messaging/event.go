package messaging

import "context"

// Event defines the contract for domain integration events
type Event interface {
	Topic() string
	Key() string
	Payload() []byte
}

// Publisher publishes integration events to a message bus (e.g. Kafka, RabbitMQ)
type Publisher interface {
	Publish(ctx context.Context, topic string, key string, payload []byte) error
}

// Subscriber subscribes to topics on the message bus
type Subscriber interface {
	Subscribe(ctx context.Context, topic string, groupID string, handler func(ctx context.Context, payload []byte) error) error
}

// GenericEvent is a basic Event implementation
type GenericEvent struct {
	EventTopic   string
	EventKey     string
	EventPayload []byte
}

func (e GenericEvent) Topic() string   { return e.EventTopic }
func (e GenericEvent) Key() string     { return e.EventKey }
func (e GenericEvent) Payload() []byte { return e.EventPayload }
