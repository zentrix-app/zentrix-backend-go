package messaging

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/segmentio/kafka-go"
)

// Event defines the standard message envelope contract.
type Event interface {
	Topic() string
	Key() string
	Payload() []byte
}

// Publisher publishes integration events to a message broker.
type Publisher interface {
	Publish(ctx context.Context, topic string, key string, payload []byte) error
	Close() error
}

// Handler defines a callback for consumed messages.
type Handler func(ctx context.Context, key string, payload []byte) error

// Subscriber subscribes to topics from a message broker.
type Subscriber interface {
	Subscribe(ctx context.Context, topic string, groupID string, handler Handler) error
	Close() error
}

// GenericEvent is a basic in-memory implementation of Event.
type GenericEvent struct {
	EventTopic   string
	EventKey     string
	EventPayload []byte
}

func (e GenericEvent) Topic() string   { return e.EventTopic }
func (e GenericEvent) Key() string     { return e.EventKey }
func (e GenericEvent) Payload() []byte { return e.EventPayload }

// KafkaPublisherConfig holds configuration for the Kafka writer.
type KafkaPublisherConfig struct {
	Brokers      []string
	BatchSize    int
	BatchTimeout time.Duration
	RequiredAcks int
}

// KafkaPublisher implements Publisher using segmentio/kafka-go.
type KafkaPublisher struct {
	writer *kafka.Writer
}

func NewKafkaPublisher(cfg KafkaPublisherConfig) *KafkaPublisher {
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 100
	}
	if cfg.BatchTimeout <= 0 {
		cfg.BatchTimeout = 10 * time.Millisecond
	}
	acks := kafka.RequireOne
	if cfg.RequiredAcks == -1 || cfg.RequiredAcks == 2 {
		acks = kafka.RequireAll
	}

	w := &kafka.Writer{
		Addr:         kafka.TCP(cfg.Brokers...),
		Balancer:     &kafka.LeastBytes{},
		BatchSize:    cfg.BatchSize,
		BatchTimeout: cfg.BatchTimeout,
		RequiredAcks: acks,
		Async:        false,
	}

	return &KafkaPublisher{writer: w}
}

func (p *KafkaPublisher) Publish(ctx context.Context, topic string, key string, payload []byte) error {
	msg := kafka.Message{
		Topic: topic,
		Key:   []byte(key),
		Value: payload,
		Time:  time.Now(),
	}
	return p.writer.WriteMessages(ctx, msg)
}

func (p *KafkaPublisher) Close() error {
	if p.writer != nil {
		return p.writer.Close()
	}
	return nil
}

// KafkaSubscriber implements Subscriber using segmentio/kafka-go Reader.
type KafkaSubscriber struct {
	brokers []string
	readers []*kafka.Reader
	mu      sync.Mutex
	closed  bool
}

func NewKafkaSubscriber(brokers []string) *KafkaSubscriber {
	return &KafkaSubscriber{
		brokers: brokers,
		readers: make([]*kafka.Reader, 0),
	}
}

func (s *KafkaSubscriber) Subscribe(ctx context.Context, topic string, groupID string, handler Handler) error {
	r := kafka.NewReader(kafka.ReaderConfig{
		Brokers:        s.brokers,
		GroupID:        groupID,
		Topic:          topic,
		MinBytes:       10e3, // 10KB
		MaxBytes:       10e6, // 10MB
		CommitInterval: 1 * time.Second,
	})

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = r.Close()
		return errors.New("subscriber is closed")
	}
	s.readers = append(s.readers, r)
	s.mu.Unlock()

	go func() {
		defer r.Close()
		for {
			select {
			case <-ctx.Done():
				return
			default:
				m, err := r.FetchMessage(ctx)
				if err != nil {
					if errors.Is(err, context.Canceled) {
						return
					}
					time.Sleep(100 * time.Millisecond)
					continue
				}

				if err := handler(ctx, string(m.Key), m.Value); err == nil {
					_ = r.CommitMessages(ctx, m)
				}
			}
		}
	}()

	return nil
}

func (s *KafkaSubscriber) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	var errs []error
	for _, r := range s.readers {
		if err := r.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("close readers error: %v", errs)
	}
	return nil
}

// MemoryBus provides an in-memory channel-based publisher & subscriber for testing and local mode.
type MemoryBus struct {
	mu          sync.RWMutex
	subscribers map[string][]Handler
}

func NewMemoryBus() *MemoryBus {
	return &MemoryBus{
		subscribers: make(map[string][]Handler),
	}
}

func (m *MemoryBus) Publish(ctx context.Context, topic string, key string, payload []byte) error {
	m.mu.RLock()
	handlers := m.subscribers[topic]
	m.mu.RUnlock()

	for _, h := range handlers {
		go func(fn Handler) {
			_ = fn(ctx, key, payload)
		}(h)
	}
	return nil
}

func (m *MemoryBus) Subscribe(ctx context.Context, topic string, groupID string, handler Handler) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.subscribers[topic] = append(m.subscribers[topic], handler)
	return nil
}

func (m *MemoryBus) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.subscribers = make(map[string][]Handler)
	return nil
}
