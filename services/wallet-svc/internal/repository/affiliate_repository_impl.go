package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type tenantUserRepository struct {
	db *gorm.DB
}

func NewTenantUserRepository(db *gorm.DB) TenantUserRepository {
	return &tenantUserRepository{db: db}
}

func (r *tenantUserRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error) {
	var user entity.TenantUser
	err := dbFor(ctx, r.db).Where("id = ?", id).First(&user).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTenantUserNotFound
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
			return nil, ErrTenantUserNotFound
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
			return nil, ErrTenantUserNotFound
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

func (r *tenantUserRepository) FindByUserID(ctx context.Context, tenantID uuid.UUID, userID uint64) (*entity.TenantUser, error) {
	var user entity.TenantUser
	err := dbFor(ctx, r.db).Where("tenant_id = ? AND user_id = ?", tenantID, userID).First(&user).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTenantUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

func (r *tenantUserRepository) FindF0ByTenant(ctx context.Context, tenantID uuid.UUID) (*entity.TenantUser, error) {
	var user entity.TenantUser
	err := dbFor(ctx, r.db).Where("tenant_id = ? AND role = 'F0'", tenantID).First(&user).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTenantUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

func (r *tenantUserRepository) FindChildren(ctx context.Context, parentID uuid.UUID) ([]*entity.TenantUser, error) {
	var users []*entity.TenantUser
	err := dbFor(ctx, r.db).Where("parent_tenant_user_id = ?", parentID).Order("created_at ASC").Find(&users).Error
	return users, err
}

type agreementRepository struct {
	db *gorm.DB
}

func NewAgreementRepository(db *gorm.DB) AgreementRepository {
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
			return nil, ErrAgreementNotFound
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
			return nil, ErrAgreementNotFound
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

func (r *agreementRepository) FindCurrentR1(ctx context.Context, tenantID, f0ID, f1ID uuid.UUID) (*entity.CommissionAgreement, error) {
	var agreement entity.CommissionAgreement
	err := dbFor(ctx, r.db).
		Where("tenant_id = ? AND parent_tenant_user_id = ? AND child_tenant_user_id = ? AND effective_to IS NULL", tenantID, f0ID, f1ID).
		Order("effective_from DESC").
		First(&agreement).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAgreementNotFound
		}
		return nil, err
	}
	return &agreement, nil
}

func (r *agreementRepository) FindCurrentR2(ctx context.Context, tenantID, f1ID uuid.UUID) (*entity.CommissionAgreement, error) {
	var agreement entity.CommissionAgreement
	err := dbFor(ctx, r.db).
		Where("tenant_id = ? AND parent_tenant_user_id = ? AND child_tenant_user_id IS NULL AND effective_to IS NULL", tenantID, f1ID).
		Order("effective_from DESC").
		First(&agreement).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAgreementNotFound
		}
		return nil, err
	}
	return &agreement, nil
}

func (r *agreementRepository) ListHistory(ctx context.Context, tenantID, parentID uuid.UUID) ([]*entity.CommissionAgreement, error) {
	var list []*entity.CommissionAgreement
	err := dbFor(ctx, r.db).
		Where("tenant_id = ? AND parent_tenant_user_id = ?", tenantID, parentID).
		Order("effective_from DESC").
		Find(&list).Error
	return list, err
}

type transactionRepository struct {
	db *gorm.DB
}

func NewTransactionRepository(db *gorm.DB) TransactionRepository {
	return &transactionRepository{db: db}
}

func (r *transactionRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.Transaction, error) {
	var tx entity.Transaction
	err := dbFor(ctx, r.db).Where("id = ?", id).First(&tx).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTransactionNotFound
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
			return nil, ErrTransactionNotFound
		}
		return nil, err
	}
	return &tx, nil
}

func (r *transactionRepository) Create(ctx context.Context, tx *entity.Transaction) error {
	return dbFor(ctx, r.db).Create(tx).Error
}

func (r *transactionRepository) SumClawbackUsd(ctx context.Context, originalTxID uuid.UUID) (decimal.Decimal, error) {
	var total decimal.NullDecimal
	err := dbFor(ctx, r.db).Model(&entity.Transaction{}).
		Select("SUM(-rebate_usd)").
		Where("original_transaction_id = ? AND type = ?", originalTxID, entity.TransactionTypeClawback).
		Scan(&total).Error
	if err != nil {
		return decimal.Zero, err
	}
	if !total.Valid {
		return decimal.Zero, nil
	}
	return total.Decimal, nil
}

func (r *transactionRepository) UpdateStatus(ctx context.Context, id uuid.UUID, status string) error {
	return dbFor(ctx, r.db).Model(&entity.Transaction{}).Where("id = ?", id).Update("status", status).Error
}

type commissionRepository struct {
	db *gorm.DB
}

func NewCommissionRepository(db *gorm.DB) CommissionRepository {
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

type walletRepository struct {
	db *gorm.DB
}

func NewWalletRepository(db *gorm.DB) WalletRepository {
	return &walletRepository{db: db}
}

func (r *walletRepository) FindByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error) {
	var wallet entity.WalletAccount
	err := dbFor(ctx, r.db).
		Where("tenant_id = ? AND tenant_user_id = ? AND currency = ?", tenantID, tenantUserID, currency).
		First(&wallet).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrWalletNotFound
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

func (r *walletRepository) GetForUpdate(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error) {
	wallet, err := r.GetOrCreate(ctx, tenantID, tenantUserID, currency)
	if err != nil {
		return nil, err
	}

	var lockedWallet entity.WalletAccount
	err = dbFor(ctx, r.db).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ?", wallet.ID).
		First(&lockedWallet).Error
	if err != nil {
		return nil, err
	}
	return &lockedWallet, nil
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
		return nil, ErrOptimisticLockFailed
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
		return nil, ErrOptimisticLockFailed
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

func (r *walletRepository) ListLedgersByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID, ledgerType string, limit, offset int) ([]entity.WalletLedger, int64, error) {
	var wallet entity.WalletAccount
	err := dbFor(ctx, r.db).Where("tenant_id = ? AND tenant_user_id = ? AND currency = 'USD'", tenantID, tenantUserID).First(&wallet).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return []entity.WalletLedger{}, 0, nil
		}
		return nil, 0, err
	}

	query := dbFor(ctx, r.db).Model(&entity.WalletLedger{}).Where("wallet_account_id = ?", wallet.ID)
	if ledgerType != "" {
		query = query.Where("type = ?", ledgerType)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	var ledgers []entity.WalletLedger
	err = query.Order("created_at DESC").Limit(limit).Offset(offset).Find(&ledgers).Error
	return ledgers, total, err
}

type withdrawalRepository struct {
	db *gorm.DB
}

func NewWithdrawalRepository(db *gorm.DB) WithdrawalRepository {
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

func (r *withdrawalRepository) ListByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID, status string, limit, offset int) ([]entity.Withdrawal, int64, error) {
	query := dbFor(ctx, r.db).Model(&entity.Withdrawal{}).Where("tenant_id = ? AND tenant_user_id = ?", tenantID, tenantUserID)
	if status != "" {
		query = query.Where("status = ?", status)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	var withdrawals []entity.Withdrawal
	err := query.Order("requested_at DESC").Limit(limit).Offset(offset).Find(&withdrawals).Error
	return withdrawals, total, err
}

func (r *withdrawalRepository) ListNeedsReview(ctx context.Context, tenantID *uuid.UUID, limit, offset int) ([]entity.Withdrawal, int64, error) {
	query := dbFor(ctx, r.db).Model(&entity.Withdrawal{}).Where("status = ?", entity.WithdrawalStatusNeedsReview)
	if tenantID != nil {
		query = query.Where("tenant_id = ?", *tenantID)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	var withdrawals []entity.Withdrawal
	err := query.Order("requested_at ASC").Limit(limit).Offset(offset).Find(&withdrawals).Error
	return withdrawals, total, err
}

func (r *withdrawalRepository) ReviewWithdrawal(ctx context.Context, id uuid.UUID, newStatus string, adminID uuid.UUID, reason string) error {
	now := time.Now().UTC()
	updates := map[string]any{
		"status":       newStatus,
		"reviewed_by":  adminID,
		"completed_at": now,
		"updated_at":   now,
	}
	if reason != "" {
		updates["failure_reason"] = reason
	}
	return dbFor(ctx, r.db).Model(&entity.Withdrawal{}).Where("id = ?", id).Updates(updates).Error
}

type userWalletRepository struct {
	db *gorm.DB
}

func NewUserWalletRepository(db *gorm.DB) UserWalletRepository {
	return &userWalletRepository{db: db}
}

func (r *userWalletRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.UserWallet, error) {
	var w entity.UserWallet
	err := dbFor(ctx, r.db).Where("id = ?", id).First(&w).Error
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func (r *userWalletRepository) FindByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID) ([]*entity.UserWallet, error) {
	var wallets []*entity.UserWallet
	err := dbFor(ctx, r.db).Where("tenant_id = ? AND tenant_user_id = ?", tenantID, tenantUserID).Order("created_at DESC").Find(&wallets).Error
	return wallets, err
}

func (r *userWalletRepository) FindByAddress(ctx context.Context, tenantID, tenantUserID uuid.UUID, address string) (*entity.UserWallet, error) {
	var w entity.UserWallet
	err := dbFor(ctx, r.db).
		Where("tenant_id = ? AND tenant_user_id = ? AND LOWER(wallet_address) = LOWER(?)", tenantID, tenantUserID, address).
		First(&w).Error
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func (r *userWalletRepository) Create(ctx context.Context, w *entity.UserWallet) error {
	return dbFor(ctx, r.db).Create(w).Error
}

func (r *userWalletRepository) Update(ctx context.Context, w *entity.UserWallet) error {
	return dbFor(ctx, r.db).Save(w).Error
}

func (r *userWalletRepository) SetDefault(ctx context.Context, tenantID, tenantUserID, walletID uuid.UUID) error {
	var target entity.UserWallet
	err := dbFor(ctx, r.db).Where("id = ? AND tenant_id = ? AND tenant_user_id = ?", walletID, tenantID, tenantUserID).First(&target).Error
	if err != nil {
		return err
	}
	if target.Status != entity.UserWalletStatusActive {
		return errors.New("cannot set inactive wallet as default")
	}

	if err := dbFor(ctx, r.db).Model(&entity.UserWallet{}).
		Where("tenant_id = ? AND tenant_user_id = ? AND is_default = true", tenantID, tenantUserID).
		Update("is_default", false).Error; err != nil {
		return err
	}

	return dbFor(ctx, r.db).Model(&entity.UserWallet{}).
		Where("id = ?", walletID).
		Update("is_default", true).Error
}

func (r *userWalletRepository) Disable(ctx context.Context, tenantID, tenantUserID, walletID uuid.UUID) error {
	return dbFor(ctx, r.db).Model(&entity.UserWallet{}).
		Where("id = ? AND tenant_id = ? AND tenant_user_id = ?", walletID, tenantID, tenantUserID).
		Updates(map[string]any{
			"status":     entity.UserWalletStatusDisabled,
			"is_default": false,
			"updated_at": time.Now().UTC(),
		}).Error
}

type walletOtpRepository struct {
	db *gorm.DB
}

func NewWalletOtpRepository(db *gorm.DB) WalletOtpRepository {
	return &walletOtpRepository{db: db}
}

func (r *walletOtpRepository) FindLatestActive(ctx context.Context, userWalletID uuid.UUID) (*entity.WalletOtp, error) {
	var otp entity.WalletOtp
	err := dbFor(ctx, r.db).
		Where("user_wallet_id = ? AND used_at IS NULL", userWalletID).
		Order("created_at DESC").
		First(&otp).Error
	if err != nil {
		return nil, err
	}
	return &otp, nil
}

func (r *walletOtpRepository) Create(ctx context.Context, otp *entity.WalletOtp) error {
	return dbFor(ctx, r.db).Create(otp).Error
}

func (r *walletOtpRepository) Update(ctx context.Context, otp *entity.WalletOtp) error {
	return dbFor(ctx, r.db).Save(otp).Error
}

type userRepository struct {
	db *gorm.DB
}

func NewUserRepository(db *gorm.DB) UserRepository {
	return &userRepository{db: db}
}

func (r *userRepository) FindByID(ctx context.Context, id uint64) (*entity.User, error) {
	var user entity.User
	if err := dbFor(ctx, r.db).First(&user, id).Error; err != nil {
		return nil, err
	}
	return &user, nil
}
