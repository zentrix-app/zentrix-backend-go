package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
)

// RecordedMessage captures raw Kafka payload and metadata for assertions.
type RecordedMessage struct {
	Topic     string
	Key       string
	Payload   []byte
	Timestamp time.Time
}

// E2EHarness provides an in-memory choreography coordinator for all 5 microservices.
type E2EHarness struct {
	Bus       *messaging.MemoryBus
	mu        sync.RWMutex
	messages  map[string][]*RecordedMessage
	notifyCh  map[string]chan struct{}
	
	// Simulated State
	Ledger       *SimulatedLedger
	HotWallet    *SimulatedHotWallet
	Notification *SimulatedNotificationReceiver
}

// NewE2EHarness initializes an integrated choreography harness.
func NewE2EHarness() *E2EHarness {
	bus := messaging.NewMemoryBus()
	h := &E2EHarness{
		Bus:          bus,
		messages:     make(map[string][]*RecordedMessage),
		notifyCh:     make(map[string]chan struct{}),
		Ledger:       NewSimulatedLedger(),
		HotWallet:    NewSimulatedHotWallet(),
		Notification: NewSimulatedNotificationReceiver(),
	}

	// Register interceptors for all canonical Kafka topics
	topics := []string{
		contracts.TopicRebateEvents,
		contracts.TopicWithdrawalsRequested,
		contracts.TopicWithdrawalsStatusUpdated,
		contracts.TopicNotificationEvents,
	}

	for _, topic := range topics {
		t := topic
		_ = bus.Subscribe(context.Background(), t, "e2e-recorder", func(ctx context.Context, key string, payload []byte) error {
			h.recordMessage(t, key, payload)
			return nil
		})
	}

	// Wire up service choreography coordinators
	h.wireChoreography()

	return h
}

func (h *E2EHarness) recordMessage(topic, key string, payload []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()

	rec := &RecordedMessage{
		Topic:     topic,
		Key:       key,
		Payload:   payload,
		Timestamp: time.Now(),
	}
	h.messages[topic] = append(h.messages[topic], rec)

	if ch, ok := h.notifyCh[topic]; ok {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// WaitForMessages blocks until the given number of messages are captured on the topic, or timeout occurs.
func (h *E2EHarness) WaitForMessages(topic string, count int, timeout time.Duration) ([]*RecordedMessage, error) {
	deadline := time.After(timeout)
	for {
		h.mu.RLock()
		msgs := h.messages[topic]
		if len(msgs) >= count {
			res := make([]*RecordedMessage, len(msgs))
			copy(res, msgs)
			h.mu.RUnlock()
			return res, nil
		}
		h.mu.RUnlock()

		select {
		case <-deadline:
			h.mu.RLock()
			current := len(h.messages[topic])
			h.mu.RUnlock()
			return nil, fmt.Errorf("timeout waiting for %d messages on topic %q (received %d)", count, topic, current)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// GetRebateEvents returns deserialized RebateEvents on broker.rebate-events.
func (h *E2EHarness) GetRebateEvents() ([]*contracts.RebateEvent, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	var events []*contracts.RebateEvent
	for _, rec := range h.messages[contracts.TopicRebateEvents] {
		var ev contracts.RebateEvent
		if err := json.Unmarshal(rec.Payload, &ev); err != nil {
			return nil, err
		}
		events = append(events, &ev)
	}
	return events, nil
}

// GetWithdrawalRequests returns deserialized WithdrawalRequestEvents.
func (h *E2EHarness) GetWithdrawalRequests() ([]*contracts.WithdrawalRequestEvent, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	var events []*contracts.WithdrawalRequestEvent
	for _, rec := range h.messages[contracts.TopicWithdrawalsRequested] {
		var ev contracts.WithdrawalRequestEvent
		if err := json.Unmarshal(rec.Payload, &ev); err != nil {
			return nil, err
		}
		events = append(events, &ev)
	}
	return events, nil
}

// GetWithdrawalStatusUpdates returns deserialized WithdrawalStatusUpdateEvents.
func (h *E2EHarness) GetWithdrawalStatusUpdates() ([]*contracts.WithdrawalStatusUpdateEvent, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	var events []*contracts.WithdrawalStatusUpdateEvent
	for _, rec := range h.messages[contracts.TopicWithdrawalsStatusUpdated] {
		var ev contracts.WithdrawalStatusUpdateEvent
		if err := json.Unmarshal(rec.Payload, &ev); err != nil {
			return nil, err
		}
		events = append(events, &ev)
	}
	return events, nil
}

// GetNotificationEvents returns deserialized NotificationEvents.
func (h *E2EHarness) GetNotificationEvents() ([]*contracts.NotificationEvent, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	var events []*contracts.NotificationEvent
	for _, rec := range h.messages[contracts.TopicNotificationEvents] {
		var ev contracts.NotificationEvent
		if err := json.Unmarshal(rec.Payload, &ev); err != nil {
			return nil, err
		}
		events = append(events, &ev)
	}
	return events, nil
}

// wireChoreography sets up the active subscribers simulating the service worker reactions.
func (h *E2EHarness) wireChoreography() {
	ctx := context.Background()

	// 1. Wallet-SVC Trade Worker: Consumes broker.rebate-events and updates ledger
	_ = h.Bus.Subscribe(ctx, contracts.TopicRebateEvents, "wallet-rebate-group", func(c context.Context, key string, payload []byte) error {
		var event contracts.RebateEvent
		if err := json.Unmarshal(payload, &event); err != nil {
			return err
		}
		return h.Ledger.ProcessRebateEvent(c, h.Bus, &event)
	})

	// 2. Payout-SVC Payout Worker: Consumes withdrawals-requested, simulates EVM signing, and publishes status
	_ = h.Bus.Subscribe(ctx, contracts.TopicWithdrawalsRequested, "payout-request-group", func(c context.Context, key string, payload []byte) error {
		var event contracts.WithdrawalRequestEvent
		if err := json.Unmarshal(payload, &event); err != nil {
			return err
		}
		return h.HotWallet.ProcessWithdrawalRequest(c, h.Bus, &event)
	})

	// 3. Wallet-SVC Settlement Worker: Consumes withdrawals-status-updated to settle balances
	_ = h.Bus.Subscribe(ctx, contracts.TopicWithdrawalsStatusUpdated, "wallet-settlement-group", func(c context.Context, key string, payload []byte) error {
		var event contracts.WithdrawalStatusUpdateEvent
		if err := json.Unmarshal(payload, &event); err != nil {
			return err
		}
		return h.Ledger.ProcessStatusUpdate(c, &event)
	})

	// 4. Notification-SVC Notification Worker: Consumes notification-events
	_ = h.Bus.Subscribe(ctx, contracts.TopicNotificationEvents, "notification-dispatch-group", func(c context.Context, key string, payload []byte) error {
		var event contracts.NotificationEvent
		if err := json.Unmarshal(payload, &event); err != nil {
			return err
		}
		return h.Notification.ProcessNotification(c, &event)
	})
}
