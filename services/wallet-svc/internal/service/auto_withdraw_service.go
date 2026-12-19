package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

var (
	ErrInvalidAutoWithdrawThreshold = errors.New("auto-withdraw threshold must be at least 10 USDT")
)

type UpdateAutoWithdrawCommand struct {
	TenantID     uuid.UUID
	TenantUserID uuid.UUID
	Enabled      bool
	Threshold    decimal.Decimal
	UserWalletID *uuid.UUID
}

type AutoWithdrawService interface {
	GetConfig(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.AutoWithdrawConfig, error)
	UpdateConfig(ctx context.Context, cmd UpdateAutoWithdrawCommand) (*entity.AutoWithdrawConfig, error)
}

type autoWithdrawService struct {
	repo           repository.AutoWithdrawRepository
	userWalletRepo repository.UserWalletRepository
	maxThreshold   decimal.Decimal
}

func NewAutoWithdrawService(
	repo repository.AutoWithdrawRepository,
	userWalletRepo repository.UserWalletRepository,
	maxThreshold decimal.Decimal,
) AutoWithdrawService {
	if !maxThreshold.IsPositive() {
		maxThreshold = DefaultMaxWithdrawal
	}
	return &autoWithdrawService{
		repo:           repo,
		userWalletRepo: userWalletRepo,
		maxThreshold:   maxThreshold,
	}
}

func (s *autoWithdrawService) GetConfig(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.AutoWithdrawConfig, error) {
	cfg, err := s.repo.Find(ctx, tenantID, tenantUserID)
	if err != nil {
		return nil, err
	}
	if cfg != nil {
		return cfg, nil
	}
	return &entity.AutoWithdrawConfig{
		TenantID:     tenantID,
		TenantUserID: tenantUserID,
		Enabled:      false,
		Threshold:    entity.DefaultAutoWithdrawThreshold,
	}, nil
}

func (s *autoWithdrawService) UpdateConfig(ctx context.Context, cmd UpdateAutoWithdrawCommand) (*entity.AutoWithdrawConfig, error) {
	if cmd.Threshold.LessThan(entity.DefaultMinWithdrawal) {
		return nil, ErrInvalidAutoWithdrawThreshold
	}
	if !cmd.Threshold.Equal(cmd.Threshold.Truncate(withdrawalAmountDecimalPlaces)) {
		return nil, ErrWithdrawalPrecision
	}
	if cmd.Threshold.GreaterThan(s.maxThreshold) {
		return nil, fmt.Errorf("%w of %s USDT", ErrWithdrawalAboveMax, s.maxThreshold.String())
	}

	walletID := cmd.UserWalletID
	if walletID != nil && *walletID != uuid.Nil {
		payout, err := s.userWalletRepo.FindByID(ctx, *walletID)
		if errors.Is(err, repository.ErrWalletNotFound) {
			return nil, ErrPayoutWalletNotActive
		}
		if err != nil {
			return nil, err
		}
		if payout.TenantID != cmd.TenantID || payout.TenantUserID != cmd.TenantUserID || payout.Status != entity.UserWalletStatusActive {
			return nil, ErrPayoutWalletNotActive
		}
	} else if cmd.Enabled {
		def, err := s.userWalletRepo.FindActiveDefault(ctx, cmd.TenantID, cmd.TenantUserID)
		if errors.Is(err, repository.ErrWalletNotFound) {
			return nil, ErrPayoutWalletNotActive
		}
		if err != nil {
			return nil, err
		}
		id := def.ID
		walletID = &id
	} else {
		walletID = nil
	}

	return s.repo.Upsert(ctx, &entity.AutoWithdrawConfig{
		TenantID:     cmd.TenantID,
		TenantUserID: cmd.TenantUserID,
		Enabled:      cmd.Enabled,
		Threshold:    cmd.Threshold,
		UserWalletID: walletID,
	})
}
