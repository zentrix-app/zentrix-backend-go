package messaging

import (
	"context"
	"testing"
	"time"

	"github.com/segmentio/kafka-go"
)

func TestNewKafkaPublisher_DefaultsAndAcks(t *testing.T) {
	p := NewKafkaPublisher(KafkaPublisherConfig{
		Brokers: []string{"localhost:9092"},
	})
	if p.writer.BatchSize != DefaultPublisherBatchSize {
		t.Errorf("expected BatchSize %d, got %d", DefaultPublisherBatchSize, p.writer.BatchSize)
	}
	if p.writer.BatchTimeout != DefaultPublisherBatchTimeout {
		t.Errorf("expected BatchTimeout %v, got %v", DefaultPublisherBatchTimeout, p.writer.BatchTimeout)
	}
	if p.writer.RequiredAcks != kafka.RequireAll {
		t.Errorf("expected RequiredAcks %v, got %v", kafka.RequireAll, p.writer.RequiredAcks)
	}

	p1 := NewKafkaPublisher(KafkaPublisherConfig{
		Brokers:      []string{"localhost:9092"},
		RequiredAcks: 1,
		BatchSize:    50,
		BatchTimeout: 5 * time.Millisecond,
	})
	if p1.writer.RequiredAcks != kafka.RequireOne {
		t.Errorf("expected RequiredAcks %v, got %v", kafka.RequireOne, p1.writer.RequiredAcks)
	}
	if p1.writer.BatchSize != 50 {
		t.Errorf("expected BatchSize 50, got %d", p1.writer.BatchSize)
	}
}

func TestKafkaPublisher_CloseIdempotent(t *testing.T) {
	p := NewKafkaPublisher(KafkaPublisherConfig{
		Brokers: []string{"localhost:9092"},
	})
	if err := p.Close(); err != nil {
		t.Fatalf("first close failed: %v", err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("second close failed: %v", err)
	}

	err := p.Publish(context.Background(), "test-topic", "key", []byte("val"))
	if err != ErrPublisherClosed {
		t.Fatalf("expected ErrPublisherClosed, got %v", err)
	}
}

func TestKafkaPublisher_NilWriterClose(t *testing.T) {
	p := &KafkaPublisher{writer: nil}
	if err := p.Close(); err != nil {
		t.Fatalf("nil writer close failed: %v", err)
	}
}

func TestKafkaPublisher_PublishActive(t *testing.T) {
	p := NewKafkaPublisher(KafkaPublisherConfig{
		Brokers: []string{"localhost:9092"},
	})
	defer p.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := p.Publish(ctx, "topic", "key", []byte("payload"))
	if err == nil {
		t.Fatal("expected error with cancelled context")
	}
}
