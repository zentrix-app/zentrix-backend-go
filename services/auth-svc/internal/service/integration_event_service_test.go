package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/domain/entity"
	"gorm.io/gorm"
)

type fakeEventRepository struct {
	claimed        []*entity.IntegrationEvent
	claimDirection entity.EventDirection
	completed      []string
	failed         []string
}

func (r *fakeEventRepository) Enqueue(context.Context, *gorm.DB, *entity.IntegrationEvent) error {
	return nil
}

func (r *fakeEventRepository) ClaimPending(
	_ context.Context,
	direction entity.EventDirection,
	_ int,
	_ time.Time,
) ([]*entity.IntegrationEvent, error) {
	r.claimDirection = direction
	return r.claimed, nil
}

func (r *fakeEventRepository) MarkCompleted(_ context.Context, id string, _ time.Time) error {
	r.completed = append(r.completed, id)
	return nil
}

func (r *fakeEventRepository) MarkFailed(_ context.Context, id, _ string, _, _ time.Time) error {
	r.failed = append(r.failed, id)
	return nil
}

type fakePublisher struct {
	failID string
}

func (p *fakePublisher) Publish(_ context.Context, event *entity.IntegrationEvent) error {
	if event.ID == p.failID {
		return errors.New("publish unavailable")
	}
	return nil
}

func TestPublishPendingUsesRepositoryContractWithoutDatabase(t *testing.T) {
	repository := &fakeEventRepository{claimed: []*entity.IntegrationEvent{
		{ID: "ok", Direction: entity.EventDirectionOutbox},
		{ID: "fail", Direction: entity.EventDirectionOutbox},
	}}
	service := NewIntegrationEventService(repository, &fakePublisher{failID: "fail"})
	service.now = func() time.Time { return time.Unix(100, 0) }

	err := service.PublishPending(context.Background(), 10)
	if err == nil {
		t.Fatal("expected aggregate processing error")
	}
	if repository.claimDirection != entity.EventDirectionOutbox {
		t.Fatalf("claim direction = %q", repository.claimDirection)
	}
	if len(repository.completed) != 1 || repository.completed[0] != "ok" {
		t.Fatalf("completed = %v", repository.completed)
	}
	if len(repository.failed) != 1 || repository.failed[0] != "fail" {
		t.Fatalf("failed = %v", repository.failed)
	}
}
