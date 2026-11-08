package messaging

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/segmentio/kafka-go"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

const (
	// DefaultMaxAttempts is the default retry limit before dead-lettering.
	DefaultMaxAttempts = 10
	// DefaultInitialBackoff is the starting backoff between retries.
	DefaultInitialBackoff = 500 * time.Millisecond
	// DefaultMaxBackoff is the upper bound on exponential backoff delay.
	DefaultMaxBackoff = 60 * time.Second
	// DefaultDLQSuffix is appended to topic names for dead-letter queuing.
	DefaultDLQSuffix = ".dlq"
	// DefaultMinBytes is the minimum batch bytes fetched from Kafka.
	DefaultMinBytes = 1
	// DefaultMaxBytes is the maximum batch bytes fetched from Kafka (10MB).
	DefaultMaxBytes = 10e6
)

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
		MaxAttempts:    DefaultMaxAttempts,
		InitialBackoff: DefaultInitialBackoff,
		MaxBackoff:     DefaultMaxBackoff,
		DLQSuffix:      DefaultDLQSuffix,
	}
}

// KafkaSubscriber implements Subscriber using segmentio/kafka-go Reader.
type KafkaSubscriber struct {
	brokers []string
	cfg     SubscriberConfig
	dlq     *kafka.Writer
	readers []*kafka.Reader
	mu      sync.Mutex
	wg      sync.WaitGroup
	closed  bool
	done    chan struct{}
	cancels []context.CancelFunc
}

// NewKafkaSubscriber creates a subscriber. An optional SubscriberConfig
// overrides DefaultSubscriberConfig.
func NewKafkaSubscriber(brokers []string, cfg ...SubscriberConfig) *KafkaSubscriber {
	c := DefaultSubscriberConfig()
	if len(cfg) > 0 {
		c = cfg[0]
	}
	if c.InitialBackoff <= 0 {
		c.InitialBackoff = DefaultInitialBackoff
	}
	if c.MaxBackoff < c.InitialBackoff {
		c.MaxBackoff = c.InitialBackoff
	}
	if c.DLQSuffix == "" {
		c.DLQSuffix = DefaultDLQSuffix
	}
	return &KafkaSubscriber{
		brokers: brokers,
		cfg:     c,
		done:    make(chan struct{}),
		dlq: &kafka.Writer{
			Addr:                   kafka.TCP(brokers...),
			Balancer:               &kafka.Hash{},
			RequiredAcks:           kafka.RequireAll,
			AllowAutoTopicCreation: true,
		},
		readers: make([]*kafka.Reader, 0),
	}
}

// Subscribe starts consuming messages from topic in a background goroutine.
// The group is joined only once the topic exists: kafka-go never assigns partitions
// of a topic that was missing when the group generation started.
func (s *KafkaSubscriber) Subscribe(ctx context.Context, topic string, groupID string, handler Handler) error {
	// Close cancels this ctx, so a consumer stuck retrying a message stops even if the caller's ctx never ends.
	ctx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		cancel()
		return ErrSubscriberClosed
	}
	s.cancels = append(s.cancels, cancel)
	s.wg.Add(1)
	s.mu.Unlock()

	go func() {
		defer s.wg.Done()
		if !s.waitForTopic(ctx, topic) {
			return
		}
		r := kafka.NewReader(kafka.ReaderConfig{
			Brokers:        s.brokers,
			GroupID:        groupID,
			Topic:          topic,
			MinBytes:       DefaultMinBytes,
			MaxBytes:       DefaultMaxBytes,
			CommitInterval: 0,
			// Pick up partitions added to the topic later.
			WatchPartitionChanges: true,
		})
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			_ = r.Close()
			return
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
		c.run(ctx)
	}()

	return nil
}

// waitForTopic retries until topic exists (creating it with broker defaults if needed);
// false means the subscriber was closed or ctx cancelled first.
func (s *KafkaSubscriber) waitForTopic(ctx context.Context, topic string) bool {
	backoff := s.cfg.InitialBackoff
	for {
		err := s.ensureTopic(ctx, topic)
		if err == nil {
			return true
		}
		if s.cfg.Logger != nil {
			s.cfg.Logger.Warn("kafka topic not ready, retrying", logger.String("topic", topic), logger.Error(err))
		}
		select {
		case <-ctx.Done():
			return false
		case <-s.done:
			return false
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, s.cfg.MaxBackoff)
	}
}

func (s *KafkaSubscriber) ensureTopic(ctx context.Context, topic string) error {
	client := &kafka.Client{Addr: kafka.TCP(s.brokers...), Timeout: 10 * time.Second}
	meta, err := client.Metadata(ctx, &kafka.MetadataRequest{Topics: []string{topic}})
	if err != nil {
		return err
	}
	for _, t := range meta.Topics {
		if t.Name == topic && t.Error == nil && len(t.Partitions) > 0 {
			return nil
		}
	}
	resp, err := client.CreateTopics(ctx, &kafka.CreateTopicsRequest{
		Topics: []kafka.TopicConfig{{Topic: topic, NumPartitions: -1, ReplicationFactor: -1}},
	})
	if err != nil {
		return err
	}
	if err := resp.Errors[topic]; err != nil && !errors.Is(err, kafka.TopicAlreadyExists) {
		return err
	}
	return nil
}

// Close gracefully closes all active readers and DLQ writer.
func (s *KafkaSubscriber) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.done)
	for _, cancel := range s.cancels {
		cancel()
	}
	readers := s.readers
	s.readers = nil
	s.mu.Unlock()

	var errs []error
	for _, r := range readers {
		if err := r.Close(); err != nil {
			errs = append(errs, err)
		}
	}

	// Wait for active consumers to finish exiting
	s.wg.Wait()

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
