package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/repository"
	"gorm.io/gorm"
)

// EventPublisher is the transport-neutral boundary for a future Kafka adapter.
type EventPublisher interface {
	Publish(ctx context.Context, event *entity.IntegrationEvent) error
}

type IntegrationEventHandler interface {
	Handle(ctx context.Context, event *entity.IntegrationEvent) error
}

type IntegrationEventService struct {
	repository repository.IntegrationEventRepository
	publisher  EventPublisher
	now        func() time.Time
	retryDelay func(retryCount int) time.Duration
}

func NewIntegrationEventService(
	eventRepository repository.IntegrationEventRepository,
	publisher EventPublisher,
) *IntegrationEventService {
	return &IntegrationEventService{
		repository: eventRepository,
		publisher:  publisher,
		now:        time.Now,
		retryDelay: func(retryCount int) time.Duration {
			if retryCount > 6 {
				retryCount = 6
			}
			return time.Minute * time.Duration(1<<retryCount)
		},
	}
}

func (s *IntegrationEventService) EnqueueInbox(
	ctx context.Context,
	tx *gorm.DB,
	externalID, eventType, aggregateID string,
	payload []byte,
) (*entity.IntegrationEvent, error) {
	return s.enqueue(ctx, tx, entity.EventDirectionInbox, externalID, eventType, aggregateID, payload)
}

func (s *IntegrationEventService) EnqueueOutbox(
	ctx context.Context,
	tx *gorm.DB,
	externalID, eventType, aggregateID string,
	payload []byte,
) (*entity.IntegrationEvent, error) {
	return s.enqueue(ctx, tx, entity.EventDirectionOutbox, externalID, eventType, aggregateID, payload)
}

func (s *IntegrationEventService) enqueue(
	ctx context.Context,
	tx *gorm.DB,
	direction entity.EventDirection,
	externalID, eventType, aggregateID string,
	payload []byte,
) (*entity.IntegrationEvent, error) {
	event, err := entity.NewIntegrationEvent(direction, externalID, eventType, aggregateID, payload)
	if err != nil {
		return nil, err
	}
	if err := s.repository.Enqueue(ctx, tx, event); err != nil {
		return nil, err
	}
	return event, nil
}

func (s *IntegrationEventService) PublishPending(ctx context.Context, limit int) error {
	if s.publisher == nil {
		return errors.New("integration event publisher is not configured")
	}
	return s.process(ctx, entity.EventDirectionOutbox, limit, s.publisher.Publish)
}

func (s *IntegrationEventService) HandlePending(
	ctx context.Context,
	limit int,
	handler IntegrationEventHandler,
) error {
	if handler == nil {
		return errors.New("integration event handler is required")
	}
	return s.process(ctx, entity.EventDirectionInbox, limit, handler.Handle)
}

func (s *IntegrationEventService) process(
	ctx context.Context,
	direction entity.EventDirection,
	limit int,
	process func(context.Context, *entity.IntegrationEvent) error,
) error {
	events, err := s.repository.ClaimPending(ctx, direction, limit, s.now())
	if err != nil {
		return err
	}
	var failures []error
	for _, event := range events {
		if err := process(ctx, event); err != nil {
			failedAt := s.now()
			retryAt := failedAt.Add(s.retryDelay(event.RetryCount))
			if markErr := s.repository.MarkFailed(ctx, event.ID, err.Error(), failedAt, retryAt); markErr != nil {
				failures = append(failures, fmt.Errorf("event %s processing failed: %v; mark failed: %w", event.ID, err, markErr))
			} else {
				failures = append(failures, fmt.Errorf("event %s processing failed: %w", event.ID, err))
			}
			continue
		}
		if err := s.repository.MarkCompleted(ctx, event.ID, s.now()); err != nil {
			failures = append(failures, fmt.Errorf("mark event %s completed: %w", event.ID, err))
		}
	}
	return errors.Join(failures...)
}
