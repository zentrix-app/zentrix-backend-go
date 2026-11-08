//go:build kafkaintegration

package messaging

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Run against a broker with topic auto-creation enabled:
// KAFKA_TEST_BROKERS=localhost:9094 go test -tags kafkaintegration ./messaging/
func TestKafka_SubscriberStartedBeforeTopicExistsReceives(t *testing.T) {
	broker := os.Getenv("KAFKA_TEST_BROKERS")
	if broker == "" {
		t.Skip("KAFKA_TEST_BROKERS not set")
	}
	topic := "it-" + uuid.NewString()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	sub := NewKafkaSubscriber([]string{broker})
	defer sub.Close()
	got := make(chan string, 1)
	if err := sub.Subscribe(ctx, topic, "it-group", func(_ context.Context, key string, _ []byte) error {
		got <- key
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second) // let the group join while the topic does not exist yet

	pub := NewKafkaPublisher(KafkaPublisherConfig{Brokers: []string{broker}})
	defer pub.Close()
	if err := pub.Publish(ctx, topic, "k1", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}

	select {
	case key := <-got:
		if key != "k1" {
			t.Fatalf("key = %q", key)
		}
	case <-ctx.Done():
		t.Fatal("subscriber that joined before the topic existed never received the message")
	}
}

func TestKafka_CloseStopsConsumerStuckRetrying(t *testing.T) {
	broker := os.Getenv("KAFKA_TEST_BROKERS")
	if broker == "" {
		t.Skip("KAFKA_TEST_BROKERS not set")
	}
	topic := "it-" + uuid.NewString()
	cfg := DefaultSubscriberConfig()
	cfg.MaxAttempts = 0
	sub := NewKafkaSubscriber([]string{broker}, cfg)
	failing := make(chan struct{}, 1)
	if err := sub.Subscribe(context.Background(), topic, "it-group", func(context.Context, string, []byte) error {
		select {
		case failing <- struct{}{}:
		default:
		}
		return errors.New("always fails")
	}); err != nil {
		t.Fatal(err)
	}
	pub := NewKafkaPublisher(KafkaPublisherConfig{Brokers: []string{broker}})
	defer pub.Close()
	for i := 0; ; i++ { // the first publish can race the topic creation
		err := pub.Publish(context.Background(), topic, "k", []byte(`{}`))
		if err == nil {
			break
		}
		if i == 20 {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
	}
	select {
	case <-failing:
	case <-time.After(60 * time.Second):
		t.Fatal("handler never ran")
	}

	closed := make(chan error, 1)
	go func() { closed <- sub.Close() }()
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("Close hangs while the consumer retries forever")
	}
}
