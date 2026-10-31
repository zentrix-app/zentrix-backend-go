package messaging

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"time"

	"github.com/segmentio/kafka-go"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

const (
	defaultFetchRetryDelay  = 500 * time.Millisecond
	defaultCommitRetryDelay = time.Second
)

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
// was handled successfully or written to the DLQ.
func (c *consumer) run(ctx context.Context) {
	for ctx.Err() == nil {
		m, err := c.reader.FetchMessage(ctx)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, io.EOF) {
				return
			}
			c.logFetchError(err)
			if !c.sleep(ctx, defaultFetchRetryDelay) {
				return
			}
			continue
		}
		if !c.deliver(ctx, m) {
			return
		}
		if !c.commitWithRetry(ctx, m) {
			return
		}
	}
}

// commitWithRetry retries committing a message until success or context cancellation.
func (c *consumer) commitWithRetry(ctx context.Context, m kafka.Message) bool {
	for ctx.Err() == nil {
		if err := c.reader.CommitMessages(ctx, m); err == nil {
			return true
		} else {
			c.logCommitError(m, err)
		}
		if !c.sleep(ctx, defaultCommitRetryDelay) {
			return false
		}
	}
	return false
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
		c.logHandlerError(m, attempt, err)
		if c.cfg.MaxAttempts > 0 && attempt >= c.cfg.MaxAttempts {
			return c.deadLetter(ctx, m, err)
		}
		if !c.sleep(ctx, backoff) {
			return false
		}
		backoff = min(backoff*2, c.cfg.MaxBackoff)
	}
}

// invoke calls the handler, converting a panic into an error.
func (c *consumer) invoke(ctx context.Context, m kafka.Message) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("handler panic: %v", r)
		}
	}()
	return c.handler(ctx, string(m.Key), m.Value)
}

// deadLetter writes the message to "<topic><suffix>", retrying until it is stored.
func (c *consumer) deadLetter(ctx context.Context, m kafka.Message, cause error) bool {
	dlqMsg := c.buildDLQMessage(m, cause)
	for {
		err := c.dlq.WriteMessages(ctx, dlqMsg)
		if err == nil {
			c.logDeadLetterSuccess(m, dlqMsg.Topic)
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		c.logDeadLetterError(dlqMsg.Topic, err)
		if !c.sleep(ctx, c.cfg.MaxBackoff) {
			return false
		}
	}
}

// buildDLQMessage constructs a dead-letter message with original metadata headers.
func (c *consumer) buildDLQMessage(m kafka.Message, cause error) kafka.Message {
	headers := make([]kafka.Header, len(m.Headers), len(m.Headers)+4)
	copy(headers, m.Headers)
	headers = append(headers,
		kafka.Header{Key: "x-original-topic", Value: []byte(m.Topic)},
		kafka.Header{Key: "x-original-partition", Value: fmt.Appendf(nil, "%d", m.Partition)},
		kafka.Header{Key: "x-original-offset", Value: fmt.Appendf(nil, "%d", m.Offset)},
		kafka.Header{Key: "x-error", Value: []byte(cause.Error())},
	)
	return kafka.Message{
		Topic:   c.topic + c.cfg.DLQSuffix,
		Key:     m.Key,
		Value:   m.Value,
		Headers: headers,
	}
}

func (c *consumer) logFetchError(err error) {
	if c.logger != nil {
		c.logger.Warn("messaging: fetch message failed, retrying",
			logger.String("topic", c.topic),
			logger.Error(err),
		)
	} else {
		log.Printf("messaging: fetch message failed topic=%s: %v", c.topic, err)
	}
}

func (c *consumer) logCommitError(m kafka.Message, err error) {
	if c.logger != nil {
		c.logger.Warn("messaging: commit message failed, retrying",
			logger.String("topic", m.Topic),
			logger.Int("partition", int(m.Partition)),
			logger.Int64("offset", m.Offset),
			logger.Error(err),
		)
	} else {
		log.Printf("messaging: commit message failed topic=%s partition=%d offset=%d: %v",
			m.Topic, m.Partition, m.Offset, err)
	}
}

func (c *consumer) logHandlerError(m kafka.Message, attempt int, err error) {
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
}

func (c *consumer) logDeadLetterSuccess(m kafka.Message, dlqTopic string) {
	if c.logger != nil {
		c.logger.Warn("messaging: message dead-lettered",
			logger.String("topic", m.Topic),
			logger.Int("partition", int(m.Partition)),
			logger.Int64("offset", m.Offset),
			logger.String("dlq_topic", dlqTopic),
		)
	} else {
		log.Printf("messaging: message dead-lettered topic=%s partition=%d offset=%d -> %s",
			m.Topic, m.Partition, m.Offset, dlqTopic)
	}
}

func (c *consumer) logDeadLetterError(dlqTopic string, err error) {
	if c.logger != nil {
		c.logger.Error("messaging: dead-letter write failed",
			logger.String("dlq_topic", dlqTopic),
			logger.Error(err),
		)
	} else {
		log.Printf("messaging: dead-letter write failed topic=%s: %v", dlqTopic, err)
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
