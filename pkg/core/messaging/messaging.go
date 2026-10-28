package messaging

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"sync"
	"time"

	"github.com/segmentio/kafka-go"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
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
}

func NewKafkaPublisher(cfg KafkaPublisherConfig) *KafkaPublisher {
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 100
	}
	if cfg.BatchTimeout <= 0 {
		cfg.BatchTimeout = 10 * time.Millisecond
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

// SubscriberConfig tunes retry and dead-letter behaviour of KafkaSubscriber.
type SubscriberConfig struct {
	// MaxAttempts is how many times a message is handled before it is sent to
	// the dead-letter topic. Zero means retry forever (never dead-letter).
	MaxAttempts int
	// InitialBackoff and MaxBackoff bound the exponential delay between attempts.
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	// DLQSuffix is appended to the source topic to build the dead-letter topic.
	DLQSuffix string
	// Logger optionally records consumer retries and dead-letter events.
	// If nil, events are logged using the standard library log.
	Logger logger.Logger
}

// DefaultSubscriberConfig retries a failing message 10 times (about 5 minutes
// with the default backoff) and then parks it on "<topic>.dlq".
func DefaultSubscriberConfig() SubscriberConfig {
	return SubscriberConfig{
		MaxAttempts:    10,
		InitialBackoff: 500 * time.Millisecond,
		MaxBackoff:     60 * time.Second,
		DLQSuffix:      ".dlq",
	}
}

// KafkaSubscriber implements Subscriber using segmentio/kafka-go Reader.
type KafkaSubscriber struct {
	brokers []string
	cfg     SubscriberConfig
	dlq     *kafka.Writer
	readers []*kafka.Reader
	mu      sync.Mutex
	closed  bool
}

// NewKafkaSubscriber creates a subscriber. An optional SubscriberConfig
// overrides DefaultSubscriberConfig.
func NewKafkaSubscriber(brokers []string, cfg ...SubscriberConfig) *KafkaSubscriber {
	c := DefaultSubscriberConfig()
	if len(cfg) > 0 {
		c = cfg[0]
	}
	if c.InitialBackoff <= 0 {
		c.InitialBackoff = 500 * time.Millisecond
	}
	if c.MaxBackoff < c.InitialBackoff {
		c.MaxBackoff = c.InitialBackoff
	}
	if c.DLQSuffix == "" {
		c.DLQSuffix = ".dlq"
	}
	return &KafkaSubscriber{
		brokers: brokers,
		cfg:     c,
		dlq: &kafka.Writer{
			Addr:                   kafka.TCP(brokers...),
			Balancer:               &kafka.Hash{},
			RequiredAcks:           kafka.RequireAll,
			AllowAutoTopicCreation: true,
		},
		readers: make([]*kafka.Reader, 0),
	}
}

func (s *KafkaSubscriber) Subscribe(ctx context.Context, topic string, groupID string, handler Handler) error {
	r := kafka.NewReader(kafka.ReaderConfig{
		Brokers:  s.brokers,
		GroupID:  groupID,
		Topic:    topic,
		MinBytes: 1, // deliver as soon as a message is available
		MaxBytes: 10e6,
		// Commit synchronously: a message is only acknowledged after the
		// handler (or the DLQ write) has succeeded.
		CommitInterval: 0,
	})

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = r.Close()
		return errors.New("subscriber is closed")
	}
	s.readers = append(s.readers, r)
	s.mu.Unlock()

	c := &consumer{
		reader:  r,
		dlq:     s.dlq,
		topic:   topic,
		cfg:     s.cfg,
		handler: handler,
		logger:  s.cfg.Logger,
		sleep:   sleepCtx,
	}
	go c.run(ctx)

	return nil
}

func (s *KafkaSubscriber) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	var errs []error
	for _, r := range s.readers {
		if err := r.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if s.dlq != nil {
		if err := s.dlq.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("close subscriber: %w", errors.Join(errs...))
	}
	return nil
}

// messageReader and messageWriter are the subsets of kafka-go used by consumer,
// so the delivery loop can be tested without a broker.
type messageReader interface {
	FetchMessage(ctx context.Context) (kafka.Message, error)
	CommitMessages(ctx context.Context, msgs ...kafka.Message) error
}

type messageWriter interface {
	WriteMessages(ctx context.Context, msgs ...kafka.Message) error
}

type consumer struct {
	reader  messageReader
	dlq     messageWriter
	topic   string
	cfg     SubscriberConfig
	handler Handler
	logger  logger.Logger
	sleep   func(ctx context.Context, d time.Duration) bool
}

// run fetches messages one at a time. A message is committed only after it
// was handled successfully or written to the DLQ, so the reader never moves
// past a message that has not been dealt with.
func (c *consumer) run(ctx context.Context) {
	for ctx.Err() == nil {
		m, err := c.reader.FetchMessage(ctx)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, io.EOF) {
				return
			}
			if !c.sleep(ctx, 500*time.Millisecond) {
				return
			}
			continue
		}
		if !c.deliver(ctx, m) {
			return
		}
		for ctx.Err() == nil {
			if err := c.reader.CommitMessages(ctx, m); err == nil {
				break
			}
			if !c.sleep(ctx, time.Second) {
				return
			}
		}
	}
}

// deliver handles one message until it succeeds or is dead-lettered.
// It returns false only when ctx is cancelled.
func (c *consumer) deliver(ctx context.Context, m kafka.Message) bool {
	backoff := c.cfg.InitialBackoff
	for attempt := 1; ; attempt++ {
		err := c.invoke(ctx, m)
		if err == nil {
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		if c.logger != nil {
			c.logger.Warn("messaging: handler failed",
				logger.String("topic", m.Topic),
				logger.Int("partition", int(m.Partition)),
				logger.Int64("offset", m.Offset),
				logger.Int("attempt", attempt),
				logger.Error(err),
			)
		} else {
			log.Printf("messaging: handler failed topic=%s partition=%d offset=%d attempt=%d: %v",
				m.Topic, m.Partition, m.Offset, attempt, err)
		}
		if c.cfg.MaxAttempts > 0 && attempt >= c.cfg.MaxAttempts {
			return c.deadLetter(ctx, m, err)
		}
		if !c.sleep(ctx, backoff) {
			return false
		}
		backoff = min(backoff*2, c.cfg.MaxBackoff)
	}
}

// invoke calls the handler, converting a panic into an error so one bad
// message cannot crash the process.
func (c *consumer) invoke(ctx context.Context, m kafka.Message) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("handler panic: %v", r)
		}
	}()
	return c.handler(ctx, string(m.Key), m.Value)
}

// deadLetter writes the message to "<topic><suffix>", retrying until it is
// stored, so the original is never committed without a copy.
func (c *consumer) deadLetter(ctx context.Context, m kafka.Message, cause error) bool {
	dlqMsg := kafka.Message{
		Topic: c.topic + c.cfg.DLQSuffix,
		Key:   m.Key,
		Value: m.Value,
		Headers: append(append([]kafka.Header{}, m.Headers...),
			kafka.Header{Key: "x-original-topic", Value: []byte(m.Topic)},
			kafka.Header{Key: "x-original-partition", Value: fmt.Appendf(nil, "%d", m.Partition)},
			kafka.Header{Key: "x-original-offset", Value: fmt.Appendf(nil, "%d", m.Offset)},
			kafka.Header{Key: "x-error", Value: []byte(cause.Error())},
		),
	}
	for {
		err := c.dlq.WriteMessages(ctx, dlqMsg)
		if err == nil {
			if c.logger != nil {
				c.logger.Warn("messaging: message dead-lettered",
					logger.String("topic", m.Topic),
					logger.Int("partition", int(m.Partition)),
					logger.Int64("offset", m.Offset),
					logger.String("dlq_topic", dlqMsg.Topic),
				)
			} else {
				log.Printf("messaging: message dead-lettered topic=%s partition=%d offset=%d -> %s",
					m.Topic, m.Partition, m.Offset, dlqMsg.Topic)
			}
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		if c.logger != nil {
			c.logger.Error("messaging: dead-letter write failed",
				logger.String("dlq_topic", dlqMsg.Topic),
				logger.Error(err),
			)
		} else {
			log.Printf("messaging: dead-letter write failed topic=%s: %v", dlqMsg.Topic, err)
		}
		if !c.sleep(ctx, c.cfg.MaxBackoff) {
			return false
		}
	}
}

// sleepCtx waits for d or until ctx is done; it reports whether ctx is still alive.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// MemoryBus provides an in-memory channel-based publisher & subscriber for testing and local mode.
type MemoryBus struct {
	mu          sync.RWMutex
	subscribers map[string][]Handler
	logger      logger.Logger
}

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

func (m *MemoryBus) Publish(ctx context.Context, topic string, key string, payload []byte) error {
	m.mu.RLock()
	handlers := m.subscribers[topic]
	m.mu.RUnlock()

	// The publisher's ctx is often an HTTP request context that is cancelled as
	// soon as the response is written; handlers must outlive it.
	hctx := context.WithoutCancel(ctx)
	for _, h := range handlers {
		go func(fn Handler) {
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
			if err := fn(hctx, key, payload); err != nil {
				if m.logger != nil {
					m.logger.Error("messaging: memory bus handler failed",
						logger.String("topic", topic),
						logger.Error(err),
					)
				} else {
					log.Printf("messaging: memory bus handler failed topic=%s: %v", topic, err)
				}
			}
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
