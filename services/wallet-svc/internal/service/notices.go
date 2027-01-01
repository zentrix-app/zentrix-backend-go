package service

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
)

// Bulk messages have their own outbox queues: one large statement or settlement must not delay an OTP that expires in minutes.
const (
	NoticeOutboxService  = contracts.ServiceWallet + "-notices"
	PartnerOutboxService = contracts.ServiceWallet + "-partner"
)

// Notifier queues member notices and partner events on the transaction in ctx, so they are sent only if it commits.
// A nil Notifier, or one without an outbox, sends nothing.
type Notifier struct {
	outbox database.OutboxRepository
}

func NewNotifier(outbox database.OutboxRepository) *Notifier {
	return &Notifier{outbox: outbox}
}

// Member queues one inbox notice; its text must never name an upline.
func (n *Notifier) Member(ctx context.Context, notice contracts.MemberNotice) error {
	if n == nil || n.outbox == nil {
		return nil
	}
	return saveOutbox(ctx, n.outbox, NoticeOutboxService, contracts.TopicNotificationEvents, notice.TenantUserID.String(), notice.Event(time.Now()))
}

// Members queues many notices in one round trip.
func (n *Notifier) Members(ctx context.Context, notices []contracts.MemberNotice) error {
	if n == nil || n.outbox == nil || len(notices) == 0 {
		return nil
	}
	now := time.Now()
	msgs := make([]*database.OutboxMessage, len(notices))
	for i, notice := range notices {
		msg, err := outboxMessage(NoticeOutboxService, contracts.TopicNotificationEvents, notice.TenantUserID.String(), notice.Event(now))
		if err != nil {
			return err
		}
		msgs[i] = msg
	}
	if err := n.outbox.SaveBatch(ctx, nil, msgs); err != nil {
		return fmt.Errorf("queue member notices: %w", err)
	}
	return nil
}

// Partner queues one event for the broker's webhooks, filling in ID and OccurredAt when they are empty.
func (n *Notifier) Partner(ctx context.Context, event contracts.PartnerEvent) error {
	return n.Partners(ctx, []contracts.PartnerEvent{event})
}

// Partners queues many events in one round trip.
func (n *Notifier) Partners(ctx context.Context, events []contracts.PartnerEvent) error {
	if n == nil || n.outbox == nil || len(events) == 0 {
		return nil
	}
	now := time.Now().UTC()
	msgs := make([]*database.OutboxMessage, len(events))
	for i, event := range events {
		if event.ID == uuid.Nil {
			event.ID = uuid.New()
		}
		if event.OccurredAt.IsZero() {
			event.OccurredAt = now
		}
		msg, err := outboxMessage(PartnerOutboxService, contracts.TopicPartnerEvents, event.ID.String(), event)
		if err != nil {
			return err
		}
		msgs[i] = msg
	}
	if err := n.outbox.SaveBatch(ctx, nil, msgs); err != nil {
		return fmt.Errorf("queue partner events: %w", err)
	}
	return nil
}

// saveOutbox queues one event on the transaction in ctx; without an outbox it does nothing.
func saveOutbox(ctx context.Context, outbox database.OutboxRepository, service, topic, key string, event any) error {
	if outbox == nil {
		return nil
	}
	msg, err := outboxMessage(service, topic, key, event)
	if err != nil {
		return err
	}
	if err := outbox.Save(ctx, nil, msg); err != nil {
		return fmt.Errorf("queue %s message: %w", topic, err)
	}
	return nil
}

func outboxMessage(service, topic, key string, event any) (*database.OutboxMessage, error) {
	payload, err := json.Marshal(event)
	if err != nil {
		return nil, fmt.Errorf("encode %s message: %w", topic, err)
	}
	return &database.OutboxMessage{
		ID:        uuid.New(),
		Service:   service,
		Topic:     topic,
		Key:       key,
		Payload:   payload,
		Status:    database.OutboxStatusPending,
		CreatedAt: time.Now().UTC(),
	}, nil
}

// moneyText shows two decimals, and more only when they are not zero.
func moneyText(d decimal.Decimal) string {
	if d.Equal(d.Truncate(2)) {
		return d.StringFixed(2)
	}
	return d.String()
}
