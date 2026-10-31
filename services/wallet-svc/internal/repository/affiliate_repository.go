package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

var (
	ErrTenantUserNotFound   = errors.New("tenant user not found")
	ErrAgreementNotFound    = errors.New("commission agreement not found")
	ErrTransactionNotFound  = errors.New("transaction not found")
	ErrWalletNotFound       = errors.New("wallet account not found")
	ErrOptimisticLockFailed = errors.New("wallet optimistic lock failed (concurrent update)")
	ErrInsufficientBalance  = errors.New("insufficient available balance")
	ErrNegativeBalanceBlock = errors.New("negative balance blocks withdrawals")
)

type TenantUserRepository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error)
	FindByExternalUUID(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error)
	FindByReferralCode(ctx context.Context, tenantID uuid.UUID, referralCode string) (*entity.TenantUser, error)
	Create(ctx context.Context, user *entity.TenantUser) error
	Update(ctx context.Context, user *entity.TenantUser) error
	FindByUserID(ctx context.Context, tenantID uuid.UUID, userID uint64) (*entity.TenantUser, error)
	FindF0ByTenant(ctx context.Context, tenantID uuid.UUID) (*entity.TenantUser, error)
	FindChildren(ctx context.Context, parentID uuid.UUID) ([]*entity.TenantUser, error)
}

type AgreementRepository interface {
	FindEffectiveR1(ctx context.Context, tenantID, f0ID, f1ID uuid.UUID, closeTime time.Time) (*entity.CommissionAgreement, error)
	FindEffectiveR2(ctx context.Context, tenantID, f1ID uuid.UUID, closeTime time.Time) (*entity.CommissionAgreement, error)
	Create(ctx context.Context, agreement *entity.CommissionAgreement) error
	CloseAgreement(ctx context.Context, id uuid.UUID, effectiveTo time.Time) error
	FindCurrentR1(ctx context.Context, tenantID, f0ID, f1ID uuid.UUID) (*entity.CommissionAgreement, error)
	FindCurrentR2(ctx context.Context, tenantID, f1ID uuid.UUID) (*entity.CommissionAgreement, error)
	ListHistory(ctx context.Context, tenantID, parentID uuid.UUID) ([]*entity.CommissionAgreement, error)
}

type TransactionRepository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*entity.Transaction, error)
	FindByExternalID(ctx context.Context, tenantID uuid.UUID, externalID string) (*entity.Transaction, error)
	Create(ctx context.Context, tx *entity.Transaction) error
	// SumClawbackUsd returns the USD already recalled from an original trade (positive).
	SumClawbackUsd(ctx context.Context, originalTxID uuid.UUID) (decimal.Decimal, error)
	UpdateStatus(ctx context.Context, id uuid.UUID, status string) error
}

type CommissionRepository interface {
	CreateCommissionTransactions(ctx context.Context, items []*entity.CommissionTransaction) error
	FindByTransactionID(ctx context.Context, transactionID uuid.UUID) ([]*entity.CommissionTransaction, error)
	FindOriginalCommissionTransactions(ctx context.Context, originalTxID uuid.UUID) ([]*entity.CommissionTransaction, error)
}

type WalletRepository interface {
	FindByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error)
	GetOrCreate(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error)
	GetForUpdate(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error)
	UpdateBalances(ctx context.Context, walletID uuid.UUID, expectedVersion int64, availDelta, pendDelta, withDelta decimal.Decimal) (*entity.WalletAccount, error)
	CreateLedger(ctx context.Context, ledger *entity.WalletLedger) error
	ListLedgersByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID, ledgerType string, limit, offset int) ([]entity.WalletLedger, int64, error)
}

type WithdrawalRepository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*entity.Withdrawal, error)
	FindByIdempotencyKey(ctx context.Context, tenantID uuid.UUID, key string) (*entity.Withdrawal, error)
	Create(ctx context.Context, w *entity.Withdrawal) error
	UpdateStatus(ctx context.Context, id uuid.UUID, status string, txHash *string, failureReason *string) error
	ListByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID, status string, limit, offset int) ([]entity.Withdrawal, int64, error)
	ListNeedsReview(ctx context.Context, tenantID *uuid.UUID, limit, offset int) ([]entity.Withdrawal, int64, error)
	ReviewWithdrawal(ctx context.Context, id uuid.UUID, newStatus string, adminID uuid.UUID, reason string) error
}

type UserWalletRepository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*entity.UserWallet, error)
	FindByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID) ([]*entity.UserWallet, error)
	FindByAddress(ctx context.Context, tenantID, tenantUserID uuid.UUID, address string) (*entity.UserWallet, error)
	Create(ctx context.Context, w *entity.UserWallet) error
	Update(ctx context.Context, w *entity.UserWallet) error
	SetDefault(ctx context.Context, tenantID, tenantUserID, walletID uuid.UUID) error
	Disable(ctx context.Context, tenantID, tenantUserID, walletID uuid.UUID) error
}

type WalletOtpRepository interface {
	FindLatestActive(ctx context.Context, userWalletID uuid.UUID) (*entity.WalletOtp, error)
	Create(ctx context.Context, otp *entity.WalletOtp) error
	Update(ctx context.Context, otp *entity.WalletOtp) error
}

type UserRepository interface {
	FindByID(ctx context.Context, id uint64) (*entity.User, error)
}
