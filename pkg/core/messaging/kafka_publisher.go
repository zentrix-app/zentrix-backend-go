package messaging

import (
	"context"
	"sync"
	"time"

	"github.com/segmentio/kafka-go"
)

const (
	// DefaultPublisherBatchSize is the default number of messages buffered before flushing.
	DefaultPublisherBatchSize = 100
	// DefaultPublisherBatchTimeout is the default duration before flushing buffered messages.
	DefaultPublisherBatchTimeout = 10 * time.Millisecond
)

// KafkaPublisherConfig holds configuration for the Kafka writer.
type KafkaPublisherConfig struct {
	Brokers      []string
	BatchSize    int
	BatchTimeout time.Duration
	// RequiredAcks: 1 waits for the partition leader only; any other value
	// (including the zero value) waits for all in-sync replicas.
	RequiredAcks int
}

// KafkaPublisher implements Publisher using segmentio/kafka-go.
type KafkaPublisher struct {
	writer *kafka.Writer
	mu     sync.RWMutex
	closed bool
}

// NewKafkaPublisher creates a new KafkaPublisher with the provided configuration.
func NewKafkaPublisher(cfg KafkaPublisherConfig) *KafkaPublisher {
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = DefaultPublisherBatchSize
	}
	if cfg.BatchTimeout <= 0 {
		cfg.BatchTimeout = DefaultPublisherBatchTimeout
	}
	acks := kafka.RequireAll
	if cfg.RequiredAcks == 1 {
		acks = kafka.RequireOne
	}

	w := &kafka.Writer{
		Addr: kafka.TCP(cfg.Brokers...),
		// Hash keeps every message with the same key on the same partition, so
		// per-key ordering (e.g. BROADCAST before CONFIRMED) is preserved.
		Balancer:     &kafka.Hash{},
		BatchSize:    cfg.BatchSize,
		BatchTimeout: cfg.BatchTimeout,
		RequiredAcks: acks,
		Async:        false,
	}

	return &KafkaPublisher{writer: w}
}

// Publish writes an integration event message to Kafka.
func (p *KafkaPublisher) Publish(ctx context.Context, topic string, key string, payload []byte) error {
	p.mu.RLock()
	if p.closed {
		p.mu.RUnlock()
		return ErrPublisherClosed
	}
	p.mu.RUnlock()

	msg := kafka.Message{
		Topic: topic,
		Key:   []byte(key),
		Value: payload,
		Time:  time.Now(),
	}
	return p.writer.WriteMessages(ctx, msg)
}

// Close closes the underlying Kafka writer.
func (p *KafkaPublisher) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	p.closed = true
	if p.writer != nil {
		return p.writer.Close()
	}
	return nil
}
