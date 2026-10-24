package repository

import (
	"context"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/entity"
)

type WithdrawalRepository interface {
	Create(ctx context.Context, withdrawal *entity.Withdrawal) (bool, error)
	FindByID(ctx context.Context, tenantID, id uuid.UUID) (*entity.Withdrawal, error)
	FindByClientWithdrawalID(ctx context.Context, tenantID uuid.UUID, clientWithdrawalID string) (*entity.Withdrawal, error)
	FindByExchangeWithdrawalID(ctx context.Context, tenantID uuid.UUID, exchangeWithdrawalID string) (*entity.Withdrawal, error)
	Update(ctx context.Context, withdrawal *entity.Withdrawal) error
}
