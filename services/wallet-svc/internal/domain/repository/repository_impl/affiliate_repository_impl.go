package repository_impl

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/repository"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// --- TenantUserRepository ---

type tenantUserRepository struct {
	db *gorm.DB
}

func NewTenantUserRepository(db *gorm.DB) repository.TenantUserRepository {
	return &tenantUserRepository{db: db}
}

func (r *tenantUserRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error) {
	var user entity.TenantUser
	err := dbFor(ctx, r.db).Where("id = ?", id).First(&user).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, repository.ErrTenantUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

func (r *tenantUserRepository) FindByExternalUUID(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error) {
	var user entity.TenantUser
	err := dbFor(ctx, r.db).Where("tenant_id = ? AND external_user_uuid = ?", tenantID, externalUUID).First(&user).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, repository.ErrTenantUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

func (r *tenantUserRepository) FindByReferralCode(ctx context.Context, tenantID uuid.UUID, referralCode string) (*entity.TenantUser, error) {
	var user entity.TenantUser
	err := dbFor(ctx, r.db).Where("tenant_id = ? AND UPPER(referral_code) = UPPER(?)", tenantID, referralCode).First(&user).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, repository.ErrTenantUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

func (r *tenantUserRepository) Create(ctx context.Context, user *entity.TenantUser) error {
	return dbFor(ctx, r.db).Create(user).Error
}

func (r *tenantUserRepository) Update(ctx context.Context, user *entity.TenantUser) error {
	return dbFor(ctx, r.db).Save(user).Error
}

// --- AgreementRepository ---

type agreementRepository struct {
	db *gorm.DB
}

func NewAgreementRepository(db *gorm.DB) repository.AgreementRepository {
	return &agreementRepository{db: db}
}

// FindEffectiveR1 finds the R1 rate set by F0 for F1 applicable at closeTime:
// effective_from <= closeTime AND (effective_to IS NULL OR effective_to > closeTime)
func (r *agreementRepository) FindEffectiveR1(ctx context.Context, tenantID, f0ID, f1ID uuid.UUID, closeTime time.Time) (*entity.CommissionAgreement, error) {
	var agreement entity.CommissionAgreement
	err := dbFor(ctx, r.db).
		Where("tenant_id = ? AND parent_tenant_user_id = ? AND child_tenant_user_id = ?", tenantID, f0ID, f1ID).
		Where("effective_from <= ? AND (effective_to IS NULL OR effective_to > ?)", closeTime, closeTime).
		Order("effective_from DESC").
		First(&agreement).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, repository.ErrAgreementNotFound
		}
		return nil, err
	}
	return &agreement, nil
}

// FindEffectiveR2 finds the R2 rate set by F1 for all their F2s (child_tenant_user_id IS NULL) at closeTime.
func (r *agreementRepository) FindEffectiveR2(ctx context.Context, tenantID, f1ID uuid.UUID, closeTime time.Time) (*entity.CommissionAgreement, error) {
	var agreement entity.CommissionAgreement
	err := dbFor(ctx, r.db).
		Where("tenant_id = ? AND parent_tenant_user_id = ? AND child_tenant_user_id IS NULL", tenantID, f1ID).
		Where("effective_from <= ? AND (effective_to IS NULL OR effective_to > ?)", closeTime, closeTime).
		Order("effective_from DESC").
		First(&agreement).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, repository.ErrAgreementNotFound
		}
		return nil, err
	}
	return &agreement, nil
}

func (r *agreementRepository) Create(ctx context.Context, agreement *entity.CommissionAgreement) error {
	return dbFor(ctx, r.db).Create(agreement).Error
}

func (r *agreementRepository) CloseAgreement(ctx context.Context, id uuid.UUID, effectiveTo time.Time) error {
	return dbFor(ctx, r.db).Model(&entity.CommissionAgreement{}).
		Where("id = ? AND effective_to IS NULL", id).
		Update("effective_to", effectiveTo).Error
}

// --- TransactionRepository ---

type transactionRepository struct {
	db *gorm.DB
}

func NewTransactionRepository(db *gorm.DB) repository.TransactionRepository {
	return &transactionRepository{db: db}
}

func (r *transactionRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.Transaction, error) {
	var tx entity.Transaction
	err := dbFor(ctx, r.db).Where("id = ?", id).First(&tx).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, repository.ErrTransactionNotFound
		}
		return nil, err
	}
	return &tx, nil
}

func (r *transactionRepository) FindByExternalID(ctx context.Context, tenantID uuid.UUID, externalID string) (*entity.Transaction, error) {
	var tx entity.Transaction
	err := dbFor(ctx, r.db).Where("tenant_id = ? AND external_transaction_id = ?", tenantID, externalID).First(&tx).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, repository.ErrTransactionNotFound
		}
		return nil, err
	}
	return &tx, nil
}

func (r *transactionRepository) Create(ctx context.Context, tx *entity.Transaction) error {
	return dbFor(ctx, r.db).Create(tx).Error
}

func (r *transactionRepository) UpdateStatus(ctx context.Context, id uuid.UUID, status string) error {
	return dbFor(ctx, r.db).Model(&entity.Transaction{}).Where("id = ?", id).Update("status", status).Error
}

// --- CommissionRepository ---

type commissionRepository struct {
	db *gorm.DB
}

func NewCommissionRepository(db *gorm.DB) repository.CommissionRepository {
	return &commissionRepository{db: db}
}

func (r *commissionRepository) CreateCommissionTransactions(ctx context.Context, items []*entity.CommissionTransaction) error {
	if len(items) == 0 {
		return nil
	}
	return dbFor(ctx, r.db).Create(&items).Error
}

func (r *commissionRepository) FindByTransactionID(ctx context.Context, transactionID uuid.UUID) ([]*entity.CommissionTransaction, error) {
	var items []*entity.CommissionTransaction
	err := dbFor(ctx, r.db).Where("transaction_id = ?", transactionID).Find(&items).Error
	return items, err
}

func (r *commissionRepository) FindOriginalCommissionTransactions(ctx context.Context, originalTxID uuid.UUID) ([]*entity.CommissionTransaction, error) {
	var items []*entity.CommissionTransaction
	err := dbFor(ctx, r.db).
		Where("transaction_id = ? AND status = ?", originalTxID, entity.CommissionStatusPosted).
		Find(&items).Error
	return items, err
}

// --- WalletRepository ---

type walletRepository struct {
	db *gorm.DB
}

func NewWalletRepository(db *gorm.DB) repository.WalletRepository {
	return &walletRepository{db: db}
}

func (r *walletRepository) FindByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error) {
	var wallet entity.WalletAccount
	err := dbFor(ctx, r.db).
		Where("tenant_id = ? AND tenant_user_id = ? AND currency = ?", tenantID, tenantUserID, currency).
		First(&wallet).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, repository.ErrWalletNotFound
		}
		return nil, err
	}
	return &wallet, nil
}

func (r *walletRepository) GetOrCreate(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error) {
	var wallet entity.WalletAccount
	err := dbFor(ctx, r.db).
		Where("tenant_id = ? AND tenant_user_id = ? AND currency = ?", tenantID, tenantUserID, currency).
		First(&wallet).Error
	if err == nil {
		return &wallet, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	wallet = entity.WalletAccount{
		ID:               uuid.New(),
		TenantID:         tenantID,
		TenantUserID:     tenantUserID,
		Currency:         currency,
		AvailableBalance: decimal.Zero,
		PendingBalance:   decimal.Zero,
		TotalWithdrawn:   decimal.Zero,
		RowVersion:       1,
		Status:           entity.WalletStatusActive,
	}
	if err := dbFor(ctx, r.db).Clauses(clause.OnConflict{DoNothing: true}).Create(&wallet).Error; err != nil {
		return nil, err
	}

	// Fetch again in case another concurrent request created it
	return r.FindByTenantUser(ctx, tenantID, tenantUserID, currency)
}

func (r *walletRepository) UpdateBalances(
	ctx context.Context,
	walletID uuid.UUID,
	expectedVersion int64,
	availDelta, pendDelta, withDelta decimal.Decimal,
) (*entity.WalletAccount, error) {
	var current entity.WalletAccount
	err := dbFor(ctx, r.db).Where("id = ?", walletID).First(&current).Error
	if err != nil {
		return nil, err
	}

	if current.RowVersion != expectedVersion {
		return nil, repository.ErrOptimisticLockFailed
	}

	newAvail := current.AvailableBalance.Add(availDelta)
	newPend := current.PendingBalance.Add(pendDelta)
	newWith := current.TotalWithdrawn.Add(withDelta)

	// Note: newAvail CAN be negative when clawback occurs per spec.
	if newPend.IsNegative() {
		return nil, errors.New("pending balance cannot be negative")
	}
	if newWith.IsNegative() {
		return nil, errors.New("total withdrawn cannot be negative")
	}

	result := dbFor(ctx, r.db).Model(&entity.WalletAccount{}).
		Where("id = ? AND row_version = ?", walletID, expectedVersion).
		Updates(map[string]any{
			"available_balance": newAvail,
			"pending_balance":   newPend,
			"total_withdrawn":   newWith,
			"row_version":       expectedVersion + 1,
			"updated_at":        time.Now().UTC(),
		})

	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, repository.ErrOptimisticLockFailed
	}

	current.AvailableBalance = newAvail
	current.PendingBalance = newPend
	current.TotalWithdrawn = newWith
	current.RowVersion = expectedVersion + 1
	return &current, nil
}

func (r *walletRepository) CreateLedger(ctx context.Context, ledger *entity.WalletLedger) error {
	return dbFor(ctx, r.db).Create(ledger).Error
}

func (r *walletRepository) ListLedgers(ctx context.Context, walletAccountID uuid.UUID) ([]entity.WalletLedger, error) {
	var ledgers []entity.WalletLedger
	err := dbFor(ctx, r.db).Where("wallet_account_id = ?", walletAccountID).Order("created_at ASC").Find(&ledgers).Error
	return ledgers, err
}

// --- WithdrawalRepository ---

type withdrawalRepository struct {
	db *gorm.DB
}

func NewWithdrawalRepository(db *gorm.DB) repository.WithdrawalRepository {
	return &withdrawalRepository{db: db}
}

func (r *withdrawalRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.Withdrawal, error) {
	var w entity.Withdrawal
	err := dbFor(ctx, r.db).Where("id = ?", id).First(&w).Error
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func (r *withdrawalRepository) FindByIdempotencyKey(ctx context.Context, tenantID uuid.UUID, key string) (*entity.Withdrawal, error) {
	var w entity.Withdrawal
	err := dbFor(ctx, r.db).Where("tenant_id = ? AND idempotency_key = ?", tenantID, key).First(&w).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &w, nil
}

func (r *withdrawalRepository) Create(ctx context.Context, w *entity.Withdrawal) error {
	return dbFor(ctx, r.db).Create(w).Error
}

func (r *withdrawalRepository) UpdateStatus(ctx context.Context, id uuid.UUID, status string, txHash *string, failureReason *string) error {
	updates := map[string]any{
		"status":     status,
		"updated_at": time.Now().UTC(),
	}
	if txHash != nil {
		updates["tx_hash"] = *txHash
	}
	if failureReason != nil {
		updates["failure_reason"] = *failureReason
	}
	return dbFor(ctx, r.db).Model(&entity.Withdrawal{}).Where("id = ?", id).Updates(updates).Error
}
