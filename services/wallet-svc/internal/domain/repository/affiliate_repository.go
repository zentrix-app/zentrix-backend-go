package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/entity"
)

var (
	ErrTenantUserNotFound   = errors.New("tenant user not found")
	ErrAgreementNotFound    = errors.New("commission agreement not found")
	ErrTransactionNotFound  = errors.New("transaction not found")
	ErrWalletNotFound       = errors.New("wallet account not found")
	ErrOptimisticLockFailed = errors.New("wallet optimistic lock failed (concurrent update)")
	ErrInsufficientBalance  = errors.New("insufficient available balance")
	ErrNegativeBalanceBlock = errors.New("negative balance blocks withdrawals")
	ErrDuplicateWithdrawal  = errors.New("duplicate withdrawal request")
)

type TenantUserRepository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error)
	FindByExternalUUID(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error)
	FindByReferralCode(ctx context.Context, tenantID uuid.UUID, referralCode string) (*entity.TenantUser, error)
	Create(ctx context.Context, user *entity.TenantUser) error
	Update(ctx context.Context, user *entity.TenantUser) error
}

type AgreementRepository interface {
	FindEffectiveR1(ctx context.Context, tenantID, f0ID, f1ID uuid.UUID, closeTime time.Time) (*entity.CommissionAgreement, error)
	FindEffectiveR2(ctx context.Context, tenantID, f1ID uuid.UUID, closeTime time.Time) (*entity.CommissionAgreement, error)
	Create(ctx context.Context, agreement *entity.CommissionAgreement) error
	CloseAgreement(ctx context.Context, id uuid.UUID, effectiveTo time.Time) error
}

type TransactionRepository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*entity.Transaction, error)
	FindByExternalID(ctx context.Context, tenantID uuid.UUID, externalID string) (*entity.Transaction, error)
	Create(ctx context.Context, tx *entity.Transaction) error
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
	UpdateBalances(ctx context.Context, walletID uuid.UUID, expectedVersion int64, availDelta, pendDelta, withDelta decimal.Decimal) (*entity.WalletAccount, error)
	CreateLedger(ctx context.Context, ledger *entity.WalletLedger) error
	ListLedgers(ctx context.Context, walletAccountID uuid.UUID) ([]entity.WalletLedger, error)
}

type WithdrawalRepository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*entity.Withdrawal, error)
	FindByIdempotencyKey(ctx context.Context, tenantID uuid.UUID, key string) (*entity.Withdrawal, error)
	Create(ctx context.Context, w *entity.Withdrawal) error
	UpdateStatus(ctx context.Context, id uuid.UUID, status string, txHash *string, failureReason *string) error
}
