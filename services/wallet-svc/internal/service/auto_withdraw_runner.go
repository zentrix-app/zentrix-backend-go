package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

const (
	// autoWithdrawKeyPrefix is refused for manual requests, so the daily key only ever belongs to the runner.
	autoWithdrawKeyPrefix = "auto:"
	autoWithdrawPageSize  = 100
	maxLastErrorLength    = 500
)

// AutoWithdrawRunner creates at most one automatic withdrawal per user per UTC day, however many replicas run it.
type AutoWithdrawRunner struct {
	txManager      repository.TransactionManager
	configs        repository.AutoWithdrawRepository
	userWalletRepo repository.UserWalletRepository
	walletRepo     repository.WalletRepository
	withdrawalRepo repository.WithdrawalRepository
	walletSvc      WalletService
	flags          FlagFunc
	log            logger.Logger
	now            func() time.Time
}

func NewAutoWithdrawRunner(
	txManager repository.TransactionManager,
	configs repository.AutoWithdrawRepository,
	userWalletRepo repository.UserWalletRepository,
	walletRepo repository.WalletRepository,
	withdrawalRepo repository.WithdrawalRepository,
	walletSvc WalletService,
	flags FlagFunc,
	log logger.Logger,
) *AutoWithdrawRunner {
	if log == nil {
		log = logger.NewNopLogger()
	}
	return &AutoWithdrawRunner{
		txManager: txManager, configs: configs, userWalletRepo: userWalletRepo, walletRepo: walletRepo,
		withdrawalRepo: withdrawalRepo, walletSvc: walletSvc, flags: flags, log: log,
		now: func() time.Time { return time.Now().UTC() },
	}
}

// RunOnce visits every due user once; one user's failure never stops the others.
func (r *AutoWithdrawRunner) RunOnce(ctx context.Context) error {
	available := map[uuid.UUID]bool{}
	after := uuid.Nil
	for ctx.Err() == nil {
		keys, err := r.configs.ListDue(ctx, utcDay(r.now()), after, autoWithdrawPageSize)
		if err != nil {
			return fmt.Errorf("list due auto-withdraw configs: %w", err)
		}
		for _, key := range keys {
			after = key.TenantUserID
			on, known := available[key.TenantID]
			if !known {
				if on, err = autoWithdrawAvailable(ctx, r.flags, key.TenantID); err != nil {
					return err
				}
				available[key.TenantID] = on
			}
			if !on {
				continue
			}
			// No HTTP request started this, so the withdrawal gets an ID of its own to follow through the payout.
			userCtx := logger.ContextWithRequestID(ctx, "auto-"+uuid.NewString())
			if err := r.runUser(userCtx, key); err != nil {
				r.log.WithContext(userCtx).Error("auto withdrawal failed, will retry",
					logger.String("tenant_user_id", key.TenantUserID.String()), logger.Error(err))
			}
		}
		if len(keys) < autoWithdrawPageSize {
			return nil
		}
	}
	return ctx.Err()
}

func (r *AutoWithdrawRunner) runUser(ctx context.Context, key repository.AutoWithdrawKey) error {
	now := r.now()
	day := utcDay(now)
	err := r.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		// Same first lock as a manual request, so replicas and the user take turns here.
		if err := r.userWalletRepo.LockByTenantUser(txCtx, key.TenantID, key.TenantUserID); err != nil {
			return err
		}
		cfg, err := r.configs.FindForUpdate(txCtx, key.TenantID, key.TenantUserID)
		if err != nil {
			return err
		}
		if cfg == nil || !cfg.Enabled || (cfg.LastAttemptAt != nil && !cfg.LastAttemptAt.Before(day)) {
			return nil
		}
		wallet, err := r.walletRepo.GetOrCreateForUpdate(txCtx, key.TenantID, key.TenantUserID, contracts.CurrencyUSD)
		if err != nil {
			return err
		}
		if wallet.Status != entity.WalletStatusActive || wallet.AvailableBalance.LessThan(cfg.Threshold) {
			return nil
		}
		busy, err := r.withdrawalRepo.HasInFlight(txCtx, key.TenantID, key.TenantUserID)
		if err != nil || busy {
			return err
		}

		var payoutWalletID uuid.UUID
		if cfg.UserWalletID != nil {
			payoutWalletID = *cfg.UserWalletID
		}
		if err := r.configs.MarkAttempt(txCtx, key, day, now, nil); err != nil {
			return err
		}
		_, err = r.walletSvc.RequestWithdrawal(txCtx, RequestWithdrawalCommand{
			TenantID:       key.TenantID,
			TenantUserID:   key.TenantUserID,
			UserWalletID:   payoutWalletID,
			Amount:         decimal.Min(wallet.AvailableBalance, r.walletSvc.WithdrawalLimits().MaxAmount).Truncate(withdrawalAmountDecimalPlaces),
			IdempotencyKey: autoWithdrawKey(key.TenantUserID, day),
			Source:         entity.WithdrawalSourceAuto,
			AdminID:        cfg.UpdatedByAdmin,
		})
		return err
	})
	switch {
	case err == nil, errors.Is(err, ErrWithdrawalsDisabled):
		return nil
	case isWithdrawalRuleError(err):
		// The rollback undid the mark above; keep the reason and wait for the next day or new settings.
		msg := err.Error()
		if len(msg) > maxLastErrorLength {
			msg = msg[:maxLastErrorLength]
		}
		return r.configs.MarkAttempt(ctx, key, day, now, &msg)
	}
	return err
}

// isWithdrawalRuleError separates a refused request from a database or network problem worth retrying.
func isWithdrawalRuleError(err error) bool {
	for _, rule := range []error{
		ErrInvalidWithdrawalAmount, ErrWithdrawalPrecision, ErrWithdrawalAboveMax, ErrIdempotencyKeyConflict,
		ErrPayoutWalletNotActive, ErrPayoutWalletCoolingDown, ErrKYCRequired, ErrMemberSuspended, repository.ErrWalletFrozen, repository.ErrNegativeBalanceBlock, repository.ErrInsufficientBalance,
	} {
		if errors.Is(err, rule) {
			return true
		}
	}
	return false
}

func autoWithdrawKey(tenantUserID uuid.UUID, day time.Time) string {
	return autoWithdrawKeyPrefix + tenantUserID.String() + ":" + day.Format("20060102")
}

func utcDay(t time.Time) time.Time { return t.UTC().Truncate(24 * time.Hour) }
