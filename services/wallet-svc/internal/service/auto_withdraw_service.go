package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/featureflag"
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
	// AdminID is set when an admin changes the setting in the member's place.
	AdminID *uuid.UUID
}

type AutoWithdrawService interface {
	GetConfig(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.AutoWithdrawConfig, error)
	UpdateConfig(ctx context.Context, cmd UpdateAutoWithdrawCommand) (*entity.AutoWithdrawConfig, error)
}

type autoWithdrawService struct {
	repo           repository.AutoWithdrawRepository
	userWalletRepo repository.UserWalletRepository
	maxThreshold   func() decimal.Decimal
	flags          FlagFunc
}

func NewAutoWithdrawService(
	repo repository.AutoWithdrawRepository,
	userWalletRepo repository.UserWalletRepository,
	maxThreshold func() decimal.Decimal,
	flags FlagFunc,
) AutoWithdrawService {
	return &autoWithdrawService{
		repo:           repo,
		userWalletRepo: userWalletRepo,
		maxThreshold:   maxThreshold,
		flags:          flags,
	}
}

func (s *autoWithdrawService) GetConfig(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.AutoWithdrawConfig, error) {
	cfg, err := s.repo.Find(ctx, tenantID, tenantUserID)
	if err != nil {
		return nil, err
	}
	if cfg == nil {
		cfg = &entity.AutoWithdrawConfig{
			TenantID:     tenantID,
			TenantUserID: tenantUserID,
			Enabled:      false,
			Threshold:    entity.DefaultAutoWithdrawThreshold,
		}
	}
	return s.withAvailability(ctx, cfg)
}

// withAvailability reports whether the platform would run this config at all.
func (s *autoWithdrawService) withAvailability(ctx context.Context, cfg *entity.AutoWithdrawConfig) (*entity.AutoWithdrawConfig, error) {
	on, err := autoWithdrawAvailable(ctx, s.flags, cfg.TenantID)
	if err != nil {
		return nil, err
	}
	cfg.Available = on
	return cfg, nil
}

// autoWithdrawAvailable needs both flags: auto withdrawals are withdrawals too.
func autoWithdrawAvailable(ctx context.Context, flags FlagFunc, tenantID uuid.UUID) (bool, error) {
	if flags == nil {
		return true, nil
	}
	for _, key := range []string{featureflag.AutoWithdraw, featureflag.Withdrawals} {
		if on, err := flags(ctx, key, tenantID); err != nil || !on {
			return false, err
		}
	}
	return true, nil
}

func (s *autoWithdrawService) UpdateConfig(ctx context.Context, cmd UpdateAutoWithdrawCommand) (*entity.AutoWithdrawConfig, error) {
	if cmd.Threshold.LessThan(entity.DefaultMinWithdrawal) {
		return nil, ErrInvalidAutoWithdrawThreshold
	}
	if !cmd.Threshold.Equal(cmd.Threshold.Truncate(withdrawalAmountDecimalPlaces)) {
		return nil, ErrWithdrawalPrecision
	}
	// Only when enabling: a threshold saved before the cap dropped must not block switching off.
	if maxThreshold := s.maxThreshold(); cmd.Enabled && cmd.Threshold.GreaterThan(maxThreshold) {
		return nil, fmt.Errorf("%w of %s USDT", ErrWithdrawalAboveMax, maxThreshold.String())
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

	saved, err := s.repo.Upsert(ctx, &entity.AutoWithdrawConfig{
		TenantID:       cmd.TenantID,
		TenantUserID:   cmd.TenantUserID,
		Enabled:        cmd.Enabled,
		Threshold:      cmd.Threshold,
		UserWalletID:   walletID,
		UpdatedByAdmin: cmd.AdminID,
	})
	if err != nil {
		return nil, err
	}
	return s.withAvailability(ctx, saved)
}
