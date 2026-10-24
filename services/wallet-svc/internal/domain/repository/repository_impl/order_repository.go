package repository_impl

import (
	"context"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/repository"
	"gorm.io/gorm"
)

type orderRepository struct{ db *gorm.DB }

func NewOrderRepository(db *gorm.DB) repository.OrderRepository {
	return &orderRepository{db: db}
}

func (r *orderRepository) Create(ctx context.Context, order *entity.Order) (bool, error) {
	return createOnce(ctx, r.db, order)
}

func (r *orderRepository) FindByID(ctx context.Context, tenantID, id uuid.UUID) (*entity.Order, error) {
	var order entity.Order
	err := dbFor(ctx, r.db).Where("tenant_id = ? AND id = ? AND is_deleted = false", tenantID, id).First(&order).Error
	return &order, mapNotFound(err)
}

func (r *orderRepository) FindByClientOrderID(ctx context.Context, tenantID uuid.UUID, clientOrderID string) (*entity.Order, error) {
	var order entity.Order
	err := dbFor(ctx, r.db).Where("tenant_id = ? AND client_order_id = ? AND is_deleted = false", tenantID, clientOrderID).First(&order).Error
	return &order, mapNotFound(err)
}

func (r *orderRepository) FindByExchangeOrderID(ctx context.Context, tenantID uuid.UUID, exchangeOrderID string) (*entity.Order, error) {
	var order entity.Order
	err := dbFor(ctx, r.db).Where("tenant_id = ? AND exchange_order_id = ? AND is_deleted = false", tenantID, exchangeOrderID).First(&order).Error
	return &order, mapNotFound(err)
}

func (r *orderRepository) Update(ctx context.Context, order *entity.Order) error {
	result := dbFor(ctx, r.db).Model(&entity.Order{}).
		Where("tenant_id = ? AND id = ? AND row_version = ? AND is_deleted = false", order.TenantID, order.ID, order.RowVersion).
		Updates(map[string]any{
			"exchange_order_id": order.ExchangeOrderID,
			"status":            order.Status,
			"failure_reason":    order.FailureReason,
			"row_version":       gorm.Expr("row_version + 1"),
		})
	if result.Error == nil && result.RowsAffected == 0 {
		return repository.ErrInvalidTransition
	}
	if result.Error == nil {
		order.RowVersion++
	}
	return result.Error
}
