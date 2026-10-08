package repository

import (
	"context"

	"github.com/google/uuid"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/domain/entity"
)

type OrderRepository interface {
	Create(ctx context.Context, order *entity.Order) (bool, error)
	FindByID(ctx context.Context, tenantID, id uuid.UUID) (*entity.Order, error)
	FindByClientOrderID(ctx context.Context, tenantID uuid.UUID, clientOrderID string) (*entity.Order, error)
	FindByExchangeOrderID(ctx context.Context, tenantID uuid.UUID, exchangeOrderID string) (*entity.Order, error)
	Update(ctx context.Context, order *entity.Order) error
}
