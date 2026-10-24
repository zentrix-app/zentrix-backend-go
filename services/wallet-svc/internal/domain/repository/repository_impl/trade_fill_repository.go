package repository_impl

import (
	"context"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/repository"
	"gorm.io/gorm"
)

type tradeFillRepository struct{ db *gorm.DB }

func NewTradeFillRepository(db *gorm.DB) repository.TradeFillRepository {
	return &tradeFillRepository{db: db}
}

func (r *tradeFillRepository) Create(ctx context.Context, fill *entity.TradeFill) (bool, error) {
	return createOnce(ctx, r.db, fill)
}

func (r *tradeFillRepository) FindByExchangeFillID(ctx context.Context, tenantID uuid.UUID, exchangeFillID string) (*entity.TradeFill, error) {
	var fill entity.TradeFill
	err := dbFor(ctx, r.db).Where("tenant_id = ? AND exchange_fill_id = ?", tenantID, exchangeFillID).First(&fill).Error
	return &fill, mapNotFound(err)
}
