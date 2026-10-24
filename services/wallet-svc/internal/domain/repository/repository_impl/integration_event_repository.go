package repository_impl

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/repository"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type integrationEventRepository struct {
	db *gorm.DB
}

func NewIntegrationEventRepository(db *gorm.DB) repository.IntegrationEventRepository {
	return &integrationEventRepository{db: db}
}

func (r *integrationEventRepository) Enqueue(ctx context.Context, tx *gorm.DB, event *entity.IntegrationEvent) error {
	if tx == nil {
		return errors.New("enqueue integration event requires caller transaction")
	}
	result := tx.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "direction"}, {Name: "external_event_id"}},
		DoNothing: true,
	}).Create(event)
	if result.Error != nil {
		return fmt.Errorf("enqueue integration event: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return repository.ErrDuplicateIntegrationEvent
	}
	return nil
}

func (r *integrationEventRepository) ClaimPending(
	ctx context.Context,
	direction entity.EventDirection,
	limit int,
	now time.Time,
) ([]*entity.IntegrationEvent, error) {
	if limit <= 0 {
		return nil, errors.New("claim limit must be positive")
	}
	var events []*entity.IntegrationEvent
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Where(
				"direction = ? AND status IN ? AND (next_retry_at IS NULL OR next_retry_at <= ?)",
				direction,
				[]entity.EventStatus{entity.EventStatusPending, entity.EventStatusFailed},
				now,
			).
			Order("created_at ASC").
			Limit(limit).
			Find(&events).Error; err != nil {
			return err
		}
		if len(events) == 0 {
			return nil
		}
		ids := make([]string, len(events))
		for index, event := range events {
			ids[index] = event.ID
		}
		if err := tx.Model(&entity.IntegrationEvent{}).
			Where("id IN ?", ids).
			Updates(map[string]any{
				"status":        entity.EventStatusProcessing,
				"claimed_at":    now,
				"last_error":    "",
				"last_error_at": nil,
			}).Error; err != nil {
			return err
		}
		for _, event := range events {
			event.Status = entity.EventStatusProcessing
			event.ClaimedAt = &now
			event.LastError = ""
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("claim integration events: %w", err)
	}
	return events, nil
}

func (r *integrationEventRepository) MarkCompleted(ctx context.Context, id string, completedAt time.Time) error {
	result := r.db.WithContext(ctx).Model(&entity.IntegrationEvent{}).
		Where("id = ? AND status = ?", id, entity.EventStatusProcessing).
		Updates(map[string]any{
			"status":        entity.EventStatusCompleted,
			"completed_at":  completedAt,
			"next_retry_at": nil,
			"last_error":    "",
			"last_error_at": nil,
		})
	if result.Error != nil {
		return fmt.Errorf("complete integration event: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func (r *integrationEventRepository) MarkFailed(ctx context.Context, id, message string, failedAt, retryAt time.Time) error {
	result := r.db.WithContext(ctx).Model(&entity.IntegrationEvent{}).
		Where("id = ? AND status = ?", id, entity.EventStatusProcessing).
		Updates(map[string]any{
			"status":        entity.EventStatusFailed,
			"retry_count":   gorm.Expr("retry_count + 1"),
			"last_error":    message,
			"last_error_at": failedAt,
			"next_retry_at": retryAt,
		})
	if result.Error != nil {
		return fmt.Errorf("fail integration event: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}
