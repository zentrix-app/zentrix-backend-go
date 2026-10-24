package repository

import (
	"context"
	"errors"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/entity"
	"gorm.io/gorm"
)

var ErrDuplicateIntegrationEvent = errors.New("integration event already exists")

type IntegrationEventRepository interface {
	// Enqueue persists the event through the caller's transaction. It never
	// creates or commits a transaction itself.
	Enqueue(ctx context.Context, tx *gorm.DB, event *entity.IntegrationEvent) error
	ClaimPending(ctx context.Context, direction entity.EventDirection, limit int, now time.Time) ([]*entity.IntegrationEvent, error)
	MarkCompleted(ctx context.Context, id string, completedAt time.Time) error
	MarkFailed(ctx context.Context, id, message string, failedAt, retryAt time.Time) error
}
