package repository_impl

import (
	"context"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/repository"
	"gorm.io/gorm"
)

type withdrawalRepository struct{ db *gorm.DB }

func NewWithdrawalRepository(db *gorm.DB) repository.WithdrawalRepository {
	return &withdrawalRepository{db: db}
}

func (r *withdrawalRepository) Create(ctx context.Context, withdrawal *entity.Withdrawal) (bool, error) {
	return createOnce(ctx, r.db, withdrawal)
}

func (r *withdrawalRepository) FindByID(ctx context.Context, tenantID, id uuid.UUID) (*entity.Withdrawal, error) {
	var withdrawal entity.Withdrawal
	err := dbFor(ctx, r.db).Where("tenant_id = ? AND id = ? AND is_deleted = false", tenantID, id).First(&withdrawal).Error
	return &withdrawal, mapNotFound(err)
}

func (r *withdrawalRepository) FindByClientWithdrawalID(ctx context.Context, tenantID uuid.UUID, clientWithdrawalID string) (*entity.Withdrawal, error) {
	var withdrawal entity.Withdrawal
	err := dbFor(ctx, r.db).Where("tenant_id = ? AND client_withdrawal_id = ? AND is_deleted = false", tenantID, clientWithdrawalID).First(&withdrawal).Error
	return &withdrawal, mapNotFound(err)
}

func (r *withdrawalRepository) FindByExchangeWithdrawalID(ctx context.Context, tenantID uuid.UUID, exchangeWithdrawalID string) (*entity.Withdrawal, error) {
	var withdrawal entity.Withdrawal
	err := dbFor(ctx, r.db).Where("tenant_id = ? AND exchange_withdrawal_id = ? AND is_deleted = false", tenantID, exchangeWithdrawalID).First(&withdrawal).Error
	return &withdrawal, mapNotFound(err)
}

func (r *withdrawalRepository) Update(ctx context.Context, withdrawal *entity.Withdrawal) error {
	result := dbFor(ctx, r.db).Model(&entity.Withdrawal{}).
		Where("tenant_id = ? AND id = ? AND row_version = ? AND is_deleted = false", withdrawal.TenantID, withdrawal.ID, withdrawal.RowVersion).
		Updates(map[string]any{
			"exchange_withdrawal_id": withdrawal.ExchangeWithdrawalID,
			"status":                 withdrawal.Status,
			"failure_reason":         withdrawal.FailureReason,
			"row_version":            gorm.Expr("row_version + 1"),
		})
	if result.Error == nil && result.RowsAffected == 0 {
		return repository.ErrInvalidTransition
	}
	if result.Error == nil {
		withdrawal.RowVersion++
	}
	return result.Error
}
