package repository

import (
	"context"

	"github.com/google/uuid"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/domain/entity"
)

type TradeFillRepository interface {
	Create(ctx context.Context, fill *entity.TradeFill) (bool, error)
	FindByExchangeFillID(ctx context.Context, tenantID uuid.UUID, exchangeFillID string) (*entity.TradeFill, error)
}
