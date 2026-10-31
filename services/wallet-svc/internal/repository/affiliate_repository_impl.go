package repository

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

// --- TenantUserRepository ---

type tenantUserRepository struct {
	db database.DBTX
}

func NewTenantUserRepository(db database.DBTX) TenantUserRepository {
	return &tenantUserRepository{db: db}
}

func (r *tenantUserRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, referral_code,
		       parent_tenant_user_id, tree_path, linked_at, status, created_at, updated_at
		FROM tenant_users
		WHERE id = $1
		LIMIT 1
	`
	var user entity.TenantUser
	err := executor.QueryRow(ctx, query, id).Scan(
		&user.ID,
		&user.TenantID,
		&user.UserID,
		&user.ExternalUserUUID,
		&user.Role,
		&user.ReferralCode,
		&user.ParentTenantUserID,
		&user.TreePath,
		&user.LinkedAt,
		&user.Status,
		&user.CreatedAt,
		&user.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

func (r *tenantUserRepository) FindByExternalUUID(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, referral_code,
		       parent_tenant_user_id, tree_path, linked_at, status, created_at, updated_at
		FROM tenant_users
		WHERE tenant_id = $1 AND external_user_uuid = $2
		LIMIT 1
	`
	var user entity.TenantUser
	err := executor.QueryRow(ctx, query, tenantID, externalUUID).Scan(
		&user.ID,
		&user.TenantID,
		&user.UserID,
		&user.ExternalUserUUID,
		&user.Role,
		&user.ReferralCode,
		&user.ParentTenantUserID,
		&user.TreePath,
		&user.LinkedAt,
		&user.Status,
		&user.CreatedAt,
		&user.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

func (r *tenantUserRepository) FindByReferralCode(ctx context.Context, tenantID uuid.UUID, referralCode string) (*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, referral_code,
		       parent_tenant_user_id, tree_path, linked_at, status, created_at, updated_at
		FROM tenant_users
		WHERE tenant_id = $1 AND UPPER(referral_code) = UPPER($2)
		LIMIT 1
	`
	var user entity.TenantUser
	err := executor.QueryRow(ctx, query, tenantID, strings.TrimSpace(referralCode)).Scan(
		&user.ID,
		&user.TenantID,
		&user.UserID,
		&user.ExternalUserUUID,
		&user.Role,
		&user.ReferralCode,
		&user.ParentTenantUserID,
		&user.TreePath,
		&user.LinkedAt,
		&user.Status,
		&user.CreatedAt,
		&user.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

func (r *tenantUserRepository) Create(ctx context.Context, user *entity.TenantUser) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if user.ID == uuid.Nil {
		user.ID = uuid.New()
	}
	now := time.Now().UTC()
	if user.CreatedAt.IsZero() {
		user.CreatedAt = now
	}
	user.UpdatedAt = now

	const query = `
		INSERT INTO tenant_users (
			id, tenant_id, user_id, external_user_uuid, role, referral_code,
			parent_tenant_user_id, tree_path, linked_at, status, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING created_at, updated_at
	`
	return executor.QueryRow(ctx, query,
		user.ID,
		user.TenantID,
		user.UserID,
		user.ExternalUserUUID,
		user.Role,
		user.ReferralCode,
		user.ParentTenantUserID,
		user.TreePath,
		user.LinkedAt,
		user.Status,
		user.CreatedAt,
		user.UpdatedAt,
	).Scan(&user.CreatedAt, &user.UpdatedAt)
}

func (r *tenantUserRepository) Update(ctx context.Context, user *entity.TenantUser) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	user.UpdatedAt = time.Now().UTC()
	const query = `
		UPDATE tenant_users
		SET tenant_id = $1, user_id = $2, external_user_uuid = $3, role = $4, referral_code = $5,
		    parent_tenant_user_id = $6, tree_path = $7, linked_at = $8, status = $9, updated_at = $10
		WHERE id = $11
	`
	cmd, err := executor.Exec(ctx, query,
		user.TenantID,
		user.UserID,
		user.ExternalUserUUID,
		user.Role,
		user.ReferralCode,
		user.ParentTenantUserID,
		user.TreePath,
		user.LinkedAt,
		user.Status,
		user.UpdatedAt,
		user.ID,
	)
	if err != nil {
		return err
	}
	if cmd.RowsAffected() == 0 {
		return ErrTenantUserNotFound
	}
	return nil
}

func (r *tenantUserRepository) FindByUserID(ctx context.Context, tenantID uuid.UUID, userID uint64) (*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, referral_code,
		       parent_tenant_user_id, tree_path, linked_at, status, created_at, updated_at
		FROM tenant_users
		WHERE tenant_id = $1 AND user_id = $2
		LIMIT 1
	`
	var user entity.TenantUser
	err := executor.QueryRow(ctx, query, tenantID, userID).Scan(
		&user.ID,
		&user.TenantID,
		&user.UserID,
		&user.ExternalUserUUID,
		&user.Role,
		&user.ReferralCode,
		&user.ParentTenantUserID,
		&user.TreePath,
		&user.LinkedAt,
		&user.Status,
		&user.CreatedAt,
		&user.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

func (r *tenantUserRepository) FindF0ByTenant(ctx context.Context, tenantID uuid.UUID) (*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, referral_code,
		       parent_tenant_user_id, tree_path, linked_at, status, created_at, updated_at
		FROM tenant_users
		WHERE tenant_id = $1 AND role = 'F0'
		LIMIT 1
	`
	var user entity.TenantUser
	err := executor.QueryRow(ctx, query, tenantID).Scan(
		&user.ID,
		&user.TenantID,
		&user.UserID,
		&user.ExternalUserUUID,
		&user.Role,
		&user.ReferralCode,
		&user.ParentTenantUserID,
		&user.TreePath,
		&user.LinkedAt,
		&user.Status,
		&user.CreatedAt,
		&user.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

func (r *tenantUserRepository) FindChildren(ctx context.Context, parentID uuid.UUID) ([]*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, referral_code,
		       parent_tenant_user_id, tree_path, linked_at, status, created_at, updated_at
		FROM tenant_users
		WHERE parent_tenant_user_id = $1
		ORDER BY created_at ASC
	`
	rows, err := executor.Query(ctx, query, parentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var users []*entity.TenantUser
	for rows.Next() {
		var user entity.TenantUser
		if err := rows.Scan(
			&user.ID,
			&user.TenantID,
			&user.UserID,
			&user.ExternalUserUUID,
			&user.Role,
			&user.ReferralCode,
			&user.ParentTenantUserID,
			&user.TreePath,
			&user.LinkedAt,
			&user.Status,
			&user.CreatedAt,
			&user.UpdatedAt,
		); err != nil {
			return nil, err
		}
		users = append(users, &user)
	}
	return users, rows.Err()
}

// --- AgreementRepository ---

type agreementRepository struct {
	db database.DBTX
}

func NewAgreementRepository(db database.DBTX) AgreementRepository {
	return &agreementRepository{db: db}
}

func (r *agreementRepository) FindEffectiveR1(ctx context.Context, tenantID, f0ID, f1ID uuid.UUID, closeTime time.Time) (*entity.CommissionAgreement, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, parent_tenant_user_id, child_tenant_user_id, rate, effective_from, effective_to, created_by, created_at
		FROM commission_agreements
		WHERE tenant_id = $1 AND parent_tenant_user_id = $2 AND child_tenant_user_id = $3
		  AND effective_from <= $4 AND (effective_to IS NULL OR effective_to > $4)
		ORDER BY effective_from DESC
		LIMIT 1
	`
	var agreement entity.CommissionAgreement
	err := executor.QueryRow(ctx, query, tenantID, f0ID, f1ID, closeTime).Scan(
		&agreement.ID,
		&agreement.TenantID,
		&agreement.ParentTenantUserID,
		&agreement.ChildTenantUserID,
		&agreement.Rate,
		&agreement.EffectiveFrom,
		&agreement.EffectiveTo,
		&agreement.CreatedBy,
		&agreement.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAgreementNotFound
		}
		return nil, err
	}
	return &agreement, nil
}

func (r *agreementRepository) FindEffectiveR2(ctx context.Context, tenantID, f1ID uuid.UUID, closeTime time.Time) (*entity.CommissionAgreement, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, parent_tenant_user_id, child_tenant_user_id, rate, effective_from, effective_to, created_by, created_at
		FROM commission_agreements
		WHERE tenant_id = $1 AND parent_tenant_user_id = $2 AND child_tenant_user_id IS NULL
		  AND effective_from <= $3 AND (effective_to IS NULL OR effective_to > $3)
		ORDER BY effective_from DESC
		LIMIT 1
	`
	var agreement entity.CommissionAgreement
	err := executor.QueryRow(ctx, query, tenantID, f1ID, closeTime).Scan(
		&agreement.ID,
		&agreement.TenantID,
		&agreement.ParentTenantUserID,
		&agreement.ChildTenantUserID,
		&agreement.Rate,
		&agreement.EffectiveFrom,
		&agreement.EffectiveTo,
		&agreement.CreatedBy,
		&agreement.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAgreementNotFound
		}
		return nil, err
	}
	return &agreement, nil
}

func (r *agreementRepository) Create(ctx context.Context, agreement *entity.CommissionAgreement) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if agreement.ID == uuid.Nil {
		agreement.ID = uuid.New()
	}
	now := time.Now().UTC()
	if agreement.CreatedAt.IsZero() {
		agreement.CreatedAt = now
	}

	const query = `
		INSERT INTO commission_agreements (
			id, tenant_id, parent_tenant_user_id, child_tenant_user_id, rate,
			effective_from, effective_to, created_by, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING created_at
	`
	return executor.QueryRow(ctx, query,
		agreement.ID,
		agreement.TenantID,
		agreement.ParentTenantUserID,
		agreement.ChildTenantUserID,
		agreement.Rate,
		agreement.EffectiveFrom,
		agreement.EffectiveTo,
		agreement.CreatedBy,
		agreement.CreatedAt,
	).Scan(&agreement.CreatedAt)
}

func (r *agreementRepository) CloseAgreement(ctx context.Context, id uuid.UUID, effectiveTo time.Time) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		UPDATE commission_agreements
		SET effective_to = $1
		WHERE id = $2 AND effective_to IS NULL
	`
	_, err := executor.Exec(ctx, query, effectiveTo, id)
	return err
}

func (r *agreementRepository) FindCurrentR1(ctx context.Context, tenantID, f0ID, f1ID uuid.UUID) (*entity.CommissionAgreement, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, parent_tenant_user_id, child_tenant_user_id, rate, effective_from, effective_to, created_by, created_at
		FROM commission_agreements
		WHERE tenant_id = $1 AND parent_tenant_user_id = $2 AND child_tenant_user_id = $3 AND effective_to IS NULL
		ORDER BY effective_from DESC
		LIMIT 1
	`
	var agreement entity.CommissionAgreement
	err := executor.QueryRow(ctx, query, tenantID, f0ID, f1ID).Scan(
		&agreement.ID,
		&agreement.TenantID,
		&agreement.ParentTenantUserID,
		&agreement.ChildTenantUserID,
		&agreement.Rate,
		&agreement.EffectiveFrom,
		&agreement.EffectiveTo,
		&agreement.CreatedBy,
		&agreement.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAgreementNotFound
		}
		return nil, err
	}
	return &agreement, nil
}

func (r *agreementRepository) FindCurrentR2(ctx context.Context, tenantID, f1ID uuid.UUID) (*entity.CommissionAgreement, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, parent_tenant_user_id, child_tenant_user_id, rate, effective_from, effective_to, created_by, created_at
		FROM commission_agreements
		WHERE tenant_id = $1 AND parent_tenant_user_id = $2 AND child_tenant_user_id IS NULL AND effective_to IS NULL
		ORDER BY effective_from DESC
		LIMIT 1
	`
	var agreement entity.CommissionAgreement
	err := executor.QueryRow(ctx, query, tenantID, f1ID).Scan(
		&agreement.ID,
		&agreement.TenantID,
		&agreement.ParentTenantUserID,
		&agreement.ChildTenantUserID,
		&agreement.Rate,
		&agreement.EffectiveFrom,
		&agreement.EffectiveTo,
		&agreement.CreatedBy,
		&agreement.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAgreementNotFound
		}
		return nil, err
	}
	return &agreement, nil
}

func (r *agreementRepository) ListHistory(ctx context.Context, tenantID, parentID uuid.UUID) ([]*entity.CommissionAgreement, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, parent_tenant_user_id, child_tenant_user_id, rate, effective_from, effective_to, created_by, created_at
		FROM commission_agreements
		WHERE tenant_id = $1 AND parent_tenant_user_id = $2
		ORDER BY effective_from DESC
	`
	rows, err := executor.Query(ctx, query, tenantID, parentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []*entity.CommissionAgreement
	for rows.Next() {
		var a entity.CommissionAgreement
		if err := rows.Scan(
			&a.ID,
			&a.TenantID,
			&a.ParentTenantUserID,
			&a.ChildTenantUserID,
			&a.Rate,
			&a.EffectiveFrom,
			&a.EffectiveTo,
			&a.CreatedBy,
			&a.CreatedAt,
		); err != nil {
			return nil, err
		}
		list = append(list, &a)
	}
	return list, rows.Err()
}

// --- TransactionRepository ---

type transactionRepository struct {
	db database.DBTX
}

func NewTransactionRepository(db database.DBTX) TransactionRepository {
	return &transactionRepository{db: db}
}

func (r *transactionRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.Transaction, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type,
		       original_transaction_id, symbol, lots, open_time, close_time, rebate_amount,
		       rebate_currency, rebate_usd, status, received_at, created_at, updated_at
		FROM transactions
		WHERE id = $1
		LIMIT 1
	`
	var tx entity.Transaction
	err := executor.QueryRow(ctx, query, id).Scan(
		&tx.ID,
		&tx.TenantID,
		&tx.TenantUserID,
		&tx.TradingAccountID,
		&tx.ExternalTransactionID,
		&tx.Type,
		&tx.OriginalTransactionID,
		&tx.Symbol,
		&tx.Lots,
		&tx.OpenTime,
		&tx.CloseTime,
		&tx.RebateAmount,
		&tx.RebateCurrency,
		&tx.RebateUsd,
		&tx.Status,
		&tx.ReceivedAt,
		&tx.CreatedAt,
		&tx.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTransactionNotFound
		}
		return nil, err
	}
	return &tx, nil
}

func (r *transactionRepository) FindByExternalID(ctx context.Context, tenantID uuid.UUID, externalID string) (*entity.Transaction, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type,
		       original_transaction_id, symbol, lots, open_time, close_time, rebate_amount,
		       rebate_currency, rebate_usd, status, received_at, created_at, updated_at
		FROM transactions
		WHERE tenant_id = $1 AND external_transaction_id = $2
		LIMIT 1
	`
	var tx entity.Transaction
	err := executor.QueryRow(ctx, query, tenantID, externalID).Scan(
		&tx.ID,
		&tx.TenantID,
		&tx.TenantUserID,
		&tx.TradingAccountID,
		&tx.ExternalTransactionID,
		&tx.Type,
		&tx.OriginalTransactionID,
		&tx.Symbol,
		&tx.Lots,
		&tx.OpenTime,
		&tx.CloseTime,
		&tx.RebateAmount,
		&tx.RebateCurrency,
		&tx.RebateUsd,
		&tx.Status,
		&tx.ReceivedAt,
		&tx.CreatedAt,
		&tx.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTransactionNotFound
		}
		return nil, err
	}
	return &tx, nil
}

func (r *transactionRepository) Create(ctx context.Context, tx *entity.Transaction) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if tx.ID == uuid.Nil {
		tx.ID = uuid.New()
	}
	now := time.Now().UTC()
	if tx.ReceivedAt.IsZero() {
		tx.ReceivedAt = now
	}
	if tx.CreatedAt.IsZero() {
		tx.CreatedAt = now
	}
	tx.UpdatedAt = now

	const query = `
		INSERT INTO transactions (
			id, tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type,
			original_transaction_id, symbol, lots, open_time, close_time, rebate_amount,
			rebate_currency, rebate_usd, status, received_at, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)
		RETURNING received_at, created_at, updated_at
	`
	return executor.QueryRow(ctx, query,
		tx.ID,
		tx.TenantID,
		tx.TenantUserID,
		tx.TradingAccountID,
		tx.ExternalTransactionID,
		tx.Type,
		tx.OriginalTransactionID,
		tx.Symbol,
		tx.Lots,
		tx.OpenTime,
		tx.CloseTime,
		tx.RebateAmount,
		tx.RebateCurrency,
		tx.RebateUsd,
		tx.Status,
		tx.ReceivedAt,
		tx.CreatedAt,
		tx.UpdatedAt,
	).Scan(&tx.ReceivedAt, &tx.CreatedAt, &tx.UpdatedAt)
}

func (r *transactionRepository) SumClawbackUsd(ctx context.Context, originalTxID uuid.UUID) (decimal.Decimal, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT COALESCE(SUM(-rebate_usd), 0)
		FROM transactions
		WHERE original_transaction_id = $1 AND type = $2
	`
	var total decimal.Decimal
	err := executor.QueryRow(ctx, query, originalTxID, entity.TransactionTypeClawback).Scan(&total)
	if err != nil {
		return decimal.Zero, err
	}
	return total, nil
}

func (r *transactionRepository) UpdateStatus(ctx context.Context, id uuid.UUID, status string) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		UPDATE transactions
		SET status = $1, updated_at = $2
		WHERE id = $3
	`
	_, err := executor.Exec(ctx, query, status, time.Now().UTC(), id)
	return err
}

// --- CommissionRepository ---

type commissionRepository struct {
	db database.DBTX
}

func NewCommissionRepository(db database.DBTX) CommissionRepository {
	return &commissionRepository{db: db}
}

func (r *commissionRepository) CreateCommissionTransactions(ctx context.Context, items []*entity.CommissionTransaction) error {
	if len(items) == 0 {
		return nil
	}
	executor := database.ResolveExecutor(ctx, r.db, nil)
	now := time.Now().UTC()
	const query = `
		INSERT INTO commission_transactions (
			id, tenant_id, transaction_id, beneficiary_tenant_user_id, role,
			r1_agreement_id, r2_agreement_id, r1_used, r2_used, base_amount,
			commission_amount, currency, status, reversal_of_id, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
	`
	for _, item := range items {
		if item.ID == uuid.Nil {
			item.ID = uuid.New()
		}
		if item.CreatedAt.IsZero() {
			item.CreatedAt = now
		}
		_, err := executor.Exec(ctx, query,
			item.ID,
			item.TenantID,
			item.TransactionID,
			item.BeneficiaryTenantUserID,
			item.Role,
			item.R1AgreementID,
			item.R2AgreementID,
			item.R1Used,
			item.R2Used,
			item.BaseAmount,
			item.CommissionAmount,
			item.Currency,
			item.Status,
			item.ReversalOfID,
			item.CreatedAt,
		)
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *commissionRepository) FindByTransactionID(ctx context.Context, transactionID uuid.UUID) ([]*entity.CommissionTransaction, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, transaction_id, beneficiary_tenant_user_id, role,
		       r1_agreement_id, r2_agreement_id, r1_used, r2_used, base_amount,
		       commission_amount, currency, status, reversal_of_id, created_at
		FROM commission_transactions
		WHERE transaction_id = $1
	`
	rows, err := executor.Query(ctx, query, transactionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []*entity.CommissionTransaction
	for rows.Next() {
		var item entity.CommissionTransaction
		if err := rows.Scan(
			&item.ID,
			&item.TenantID,
			&item.TransactionID,
			&item.BeneficiaryTenantUserID,
			&item.Role,
			&item.R1AgreementID,
			&item.R2AgreementID,
			&item.R1Used,
			&item.R2Used,
			&item.BaseAmount,
			&item.CommissionAmount,
			&item.Currency,
			&item.Status,
			&item.ReversalOfID,
			&item.CreatedAt,
		); err != nil {
			return nil, err
		}
		items = append(items, &item)
	}
	return items, rows.Err()
}

func (r *commissionRepository) FindOriginalCommissionTransactions(ctx context.Context, originalTxID uuid.UUID) ([]*entity.CommissionTransaction, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, transaction_id, beneficiary_tenant_user_id, role,
		       r1_agreement_id, r2_agreement_id, r1_used, r2_used, base_amount,
		       commission_amount, currency, status, reversal_of_id, created_at
		FROM commission_transactions
		WHERE transaction_id = $1 AND status = 'POSTED'
	`
	rows, err := executor.Query(ctx, query, originalTxID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []*entity.CommissionTransaction
	for rows.Next() {
		var item entity.CommissionTransaction
		if err := rows.Scan(
			&item.ID,
			&item.TenantID,
			&item.TransactionID,
			&item.BeneficiaryTenantUserID,
			&item.Role,
			&item.R1AgreementID,
			&item.R2AgreementID,
			&item.R1Used,
			&item.R2Used,
			&item.BaseAmount,
			&item.CommissionAmount,
			&item.Currency,
			&item.Status,
			&item.ReversalOfID,
			&item.CreatedAt,
		); err != nil {
			return nil, err
		}
		items = append(items, &item)
	}
	return items, rows.Err()
}

// --- WalletRepository ---

type walletRepository struct {
	db database.DBTX
}

func NewWalletRepository(db database.DBTX) WalletRepository {
	return &walletRepository{db: db}
}

func (r *walletRepository) FindByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, tenant_user_id, currency, available_balance, pending_balance,
		       total_withdrawn, row_version, status, created_at, updated_at
		FROM wallet_accounts
		WHERE tenant_id = $1 AND tenant_user_id = $2 AND currency = $3
		LIMIT 1
	`
	var wallet entity.WalletAccount
	err := executor.QueryRow(ctx, query, tenantID, tenantUserID, currency).Scan(
		&wallet.ID,
		&wallet.TenantID,
		&wallet.TenantUserID,
		&wallet.Currency,
		&wallet.AvailableBalance,
		&wallet.PendingBalance,
		&wallet.TotalWithdrawn,
		&wallet.RowVersion,
		&wallet.Status,
		&wallet.CreatedAt,
		&wallet.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrWalletNotFound
		}
		return nil, err
	}
	return &wallet, nil
}

func (r *walletRepository) GetOrCreate(ctx context.Context, tenantID, tenantUserID uuid.UUID, currency string) (*entity.WalletAccount, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	id := uuid.New()
	now := time.Now().UTC()

	const query = `
		INSERT INTO wallet_accounts (
			id, tenant_id, tenant_user_id, currency, available_balance, pending_balance,
			total_withdrawn, row_version, status, created_at, updated_at
		) VALUES ($1, $2, $3, $4, 0, 0, 0, 1, 'ACTIVE', $5, $5)
		ON CONFLICT (tenant_id, tenant_user_id, currency) DO NOTHING
	`
	if _, err := executor.Exec(ctx, query, id, tenantID, tenantUserID, currency, now); err != nil {
		return nil, err
	}

	return r.FindByTenantUser(ctx, tenantID, tenantUserID, currency)
}

func (r *walletRepository) UpdateBalances(
	ctx context.Context,
	walletID uuid.UUID,
	expectedVersion int64,
	availDelta, pendDelta, withDelta decimal.Decimal,
) (*entity.WalletAccount, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const selectQuery = `
		SELECT id, tenant_id, tenant_user_id, currency, available_balance, pending_balance,
		       total_withdrawn, row_version, status, created_at, updated_at
		FROM wallet_accounts
		WHERE id = $1
		LIMIT 1
	`
	var current entity.WalletAccount
	err := executor.QueryRow(ctx, selectQuery, walletID).Scan(
		&current.ID,
		&current.TenantID,
		&current.TenantUserID,
		&current.Currency,
		&current.AvailableBalance,
		&current.PendingBalance,
		&current.TotalWithdrawn,
		&current.RowVersion,
		&current.Status,
		&current.CreatedAt,
		&current.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}

	if current.RowVersion != expectedVersion {
		return nil, ErrOptimisticLockFailed
	}

	newAvail := current.AvailableBalance.Add(availDelta)
	newPend := current.PendingBalance.Add(pendDelta)
	newWith := current.TotalWithdrawn.Add(withDelta)

	if newPend.IsNegative() {
		return nil, errors.New("pending balance cannot be negative")
	}
	if newWith.IsNegative() {
		return nil, errors.New("total withdrawn cannot be negative")
	}

	now := time.Now().UTC()
	const updateQuery = `
		UPDATE wallet_accounts
		SET available_balance = $1, pending_balance = $2, total_withdrawn = $3,
		    row_version = $4, updated_at = $5
		WHERE id = $6 AND row_version = $7
	`
	cmd, err := executor.Exec(ctx, updateQuery, newAvail, newPend, newWith, expectedVersion+1, now, walletID, expectedVersion)
	if err != nil {
		return nil, err
	}
	if cmd.RowsAffected() == 0 {
		return nil, ErrOptimisticLockFailed
	}

	current.AvailableBalance = newAvail
	current.PendingBalance = newPend
	current.TotalWithdrawn = newWith
	current.RowVersion = expectedVersion + 1
	current.UpdatedAt = now
	return &current, nil
}

func (r *walletRepository) CreateLedger(ctx context.Context, ledger *entity.WalletLedger) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if ledger.ID == uuid.Nil {
		ledger.ID = uuid.New()
	}
	if ledger.CreatedAt.IsZero() {
		ledger.CreatedAt = time.Now().UTC()
	}

	const query = `
		INSERT INTO wallet_ledgers (
			id, tenant_id, wallet_account_id, type, amount, available_before, available_after,
			pending_before, pending_after, reference_type, reference_id, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING created_at
	`
	return executor.QueryRow(ctx, query,
		ledger.ID,
		ledger.TenantID,
		ledger.WalletAccountID,
		ledger.Type,
		ledger.Amount,
		ledger.AvailableBefore,
		ledger.AvailableAfter,
		ledger.PendingBefore,
		ledger.PendingAfter,
		ledger.ReferenceType,
		ledger.ReferenceID,
		ledger.CreatedAt,
	).Scan(&ledger.CreatedAt)
}

func (r *walletRepository) ListLedgers(ctx context.Context, walletAccountID uuid.UUID) ([]entity.WalletLedger, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, wallet_account_id, type, amount, available_before, available_after,
		       pending_before, pending_after, reference_type, reference_id, created_at
		FROM wallet_ledgers
		WHERE wallet_account_id = $1
		ORDER BY created_at ASC
	`
	rows, err := executor.Query(ctx, query, walletAccountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var ledgers []entity.WalletLedger
	for rows.Next() {
		var l entity.WalletLedger
		if err := rows.Scan(
			&l.ID,
			&l.TenantID,
			&l.WalletAccountID,
			&l.Type,
			&l.Amount,
			&l.AvailableBefore,
			&l.AvailableAfter,
			&l.PendingBefore,
			&l.PendingAfter,
			&l.ReferenceType,
			&l.ReferenceID,
			&l.CreatedAt,
		); err != nil {
			return nil, err
		}
		ledgers = append(ledgers, l)
	}
	return ledgers, rows.Err()
}

// --- WithdrawalRepository ---

type withdrawalRepository struct {
	db database.DBTX
}

func NewWithdrawalRepository(db database.DBTX) WithdrawalRepository {
	return &withdrawalRepository{db: db}
}

func (r *withdrawalRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.Withdrawal, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, tenant_user_id, wallet_account_id, user_wallet_id, amount, fee,
		       receive_amount, network, wallet_address, status, tx_hash, idempotency_key,
		       requested_at, broadcast_at, confirmed_block, completed_at, failure_reason,
		       reviewed_by, created_at, updated_at
		FROM withdrawals
		WHERE id = $1
		LIMIT 1
	`
	var w entity.Withdrawal
	err := executor.QueryRow(ctx, query, id).Scan(
		&w.ID,
		&w.TenantID,
		&w.TenantUserID,
		&w.WalletAccountID,
		&w.UserWalletID,
		&w.Amount,
		&w.Fee,
		&w.ReceiveAmount,
		&w.Network,
		&w.WalletAddress,
		&w.Status,
		&w.TxHash,
		&w.IdempotencyKey,
		&w.RequestedAt,
		&w.BroadcastAt,
		&w.ConfirmedBlock,
		&w.CompletedAt,
		&w.FailureReason,
		&w.ReviewedBy,
		&w.CreatedAt,
		&w.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func (r *withdrawalRepository) FindByIdempotencyKey(ctx context.Context, tenantID uuid.UUID, key string) (*entity.Withdrawal, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, tenant_user_id, wallet_account_id, user_wallet_id, amount, fee,
		       receive_amount, network, wallet_address, status, tx_hash, idempotency_key,
		       requested_at, broadcast_at, confirmed_block, completed_at, failure_reason,
		       reviewed_by, created_at, updated_at
		FROM withdrawals
		WHERE tenant_id = $1 AND idempotency_key = $2
		LIMIT 1
	`
	var w entity.Withdrawal
	err := executor.QueryRow(ctx, query, tenantID, key).Scan(
		&w.ID,
		&w.TenantID,
		&w.TenantUserID,
		&w.WalletAccountID,
		&w.UserWalletID,
		&w.Amount,
		&w.Fee,
		&w.ReceiveAmount,
		&w.Network,
		&w.WalletAddress,
		&w.Status,
		&w.TxHash,
		&w.IdempotencyKey,
		&w.RequestedAt,
		&w.BroadcastAt,
		&w.ConfirmedBlock,
		&w.CompletedAt,
		&w.FailureReason,
		&w.ReviewedBy,
		&w.CreatedAt,
		&w.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &w, nil
}

func (r *withdrawalRepository) Create(ctx context.Context, w *entity.Withdrawal) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if w.ID == uuid.Nil {
		w.ID = uuid.New()
	}
	now := time.Now().UTC()
	if w.RequestedAt.IsZero() {
		w.RequestedAt = now
	}
	if w.CreatedAt.IsZero() {
		w.CreatedAt = now
	}
	w.UpdatedAt = now

	const query = `
		INSERT INTO withdrawals (
			id, tenant_id, tenant_user_id, wallet_account_id, user_wallet_id, amount, fee,
			receive_amount, network, wallet_address, status, tx_hash, idempotency_key,
			requested_at, broadcast_at, confirmed_block, completed_at, failure_reason,
			reviewed_by, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21)
		RETURNING requested_at, created_at, updated_at
	`
	return executor.QueryRow(ctx, query,
		w.ID,
		w.TenantID,
		w.TenantUserID,
		w.WalletAccountID,
		w.UserWalletID,
		w.Amount,
		w.Fee,
		w.ReceiveAmount,
		w.Network,
		w.WalletAddress,
		w.Status,
		w.TxHash,
		w.IdempotencyKey,
		w.RequestedAt,
		w.BroadcastAt,
		w.ConfirmedBlock,
		w.CompletedAt,
		w.FailureReason,
		w.ReviewedBy,
		w.CreatedAt,
		w.UpdatedAt,
	).Scan(&w.RequestedAt, &w.CreatedAt, &w.UpdatedAt)
}

func (r *withdrawalRepository) UpdateStatus(ctx context.Context, id uuid.UUID, status string, txHash *string, failureReason *string) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	now := time.Now().UTC()
	const query = `
		UPDATE withdrawals
		SET status = $1,
		    tx_hash = COALESCE($2, tx_hash),
		    failure_reason = COALESCE($3, failure_reason),
		    updated_at = $4
		WHERE id = $5
	`
	_, err := executor.Exec(ctx, query, status, txHash, failureReason, now, id)
	return err
}

// --- UserWalletRepository ---

type userWalletRepository struct {
	db database.DBTX
}

func NewUserWalletRepository(db database.DBTX) UserWalletRepository {
	return &userWalletRepository{db: db}
}

func (r *userWalletRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.UserWallet, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, tenant_user_id, network, wallet_address, status,
		       verified_at, is_default, created_at, updated_at
		FROM user_wallets
		WHERE id = $1
		LIMIT 1
	`
	var w entity.UserWallet
	err := executor.QueryRow(ctx, query, id).Scan(
		&w.ID,
		&w.TenantID,
		&w.TenantUserID,
		&w.Network,
		&w.WalletAddress,
		&w.Status,
		&w.VerifiedAt,
		&w.IsDefault,
		&w.CreatedAt,
		&w.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func (r *userWalletRepository) FindByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID) ([]*entity.UserWallet, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, tenant_user_id, network, wallet_address, status,
		       verified_at, is_default, created_at, updated_at
		FROM user_wallets
		WHERE tenant_id = $1 AND tenant_user_id = $2
		ORDER BY created_at DESC
	`
	rows, err := executor.Query(ctx, query, tenantID, tenantUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var wallets []*entity.UserWallet
	for rows.Next() {
		var w entity.UserWallet
		if err := rows.Scan(
			&w.ID,
			&w.TenantID,
			&w.TenantUserID,
			&w.Network,
			&w.WalletAddress,
			&w.Status,
			&w.VerifiedAt,
			&w.IsDefault,
			&w.CreatedAt,
			&w.UpdatedAt,
		); err != nil {
			return nil, err
		}
		wallets = append(wallets, &w)
	}
	return wallets, rows.Err()
}

func (r *userWalletRepository) FindActiveDefault(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.UserWallet, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const queryDefault = `
		SELECT id, tenant_id, tenant_user_id, network, wallet_address, status,
		       verified_at, is_default, created_at, updated_at
		FROM user_wallets
		WHERE tenant_id = $1 AND tenant_user_id = $2 AND status = 'ACTIVE' AND is_default = true
		LIMIT 1
	`
	var w entity.UserWallet
	err := executor.QueryRow(ctx, queryDefault, tenantID, tenantUserID).Scan(
		&w.ID,
		&w.TenantID,
		&w.TenantUserID,
		&w.Network,
		&w.WalletAddress,
		&w.Status,
		&w.VerifiedAt,
		&w.IsDefault,
		&w.CreatedAt,
		&w.UpdatedAt,
	)
	if err == nil {
		return &w, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}

	const queryActive = `
		SELECT id, tenant_id, tenant_user_id, network, wallet_address, status,
		       verified_at, is_default, created_at, updated_at
		FROM user_wallets
		WHERE tenant_id = $1 AND tenant_user_id = $2 AND status = 'ACTIVE'
		LIMIT 1
	`
	err = executor.QueryRow(ctx, queryActive, tenantID, tenantUserID).Scan(
		&w.ID,
		&w.TenantID,
		&w.TenantUserID,
		&w.Network,
		&w.WalletAddress,
		&w.Status,
		&w.VerifiedAt,
		&w.IsDefault,
		&w.CreatedAt,
		&w.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func (r *userWalletRepository) FindByAddress(ctx context.Context, tenantID, tenantUserID uuid.UUID, address string) (*entity.UserWallet, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, tenant_user_id, network, wallet_address, status,
		       verified_at, is_default, created_at, updated_at
		FROM user_wallets
		WHERE tenant_id = $1 AND tenant_user_id = $2 AND LOWER(wallet_address) = LOWER($3)
		LIMIT 1
	`
	var w entity.UserWallet
	err := executor.QueryRow(ctx, query, tenantID, tenantUserID, strings.TrimSpace(address)).Scan(
		&w.ID,
		&w.TenantID,
		&w.TenantUserID,
		&w.Network,
		&w.WalletAddress,
		&w.Status,
		&w.VerifiedAt,
		&w.IsDefault,
		&w.CreatedAt,
		&w.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func (r *userWalletRepository) Create(ctx context.Context, w *entity.UserWallet) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if w.ID == uuid.Nil {
		w.ID = uuid.New()
	}
	now := time.Now().UTC()
	if w.CreatedAt.IsZero() {
		w.CreatedAt = now
	}
	w.UpdatedAt = now

	const query = `
		INSERT INTO user_wallets (
			id, tenant_id, tenant_user_id, network, wallet_address, status,
			verified_at, is_default, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING created_at, updated_at
	`
	return executor.QueryRow(ctx, query,
		w.ID,
		w.TenantID,
		w.TenantUserID,
		w.Network,
		w.WalletAddress,
		w.Status,
		w.VerifiedAt,
		w.IsDefault,
		w.CreatedAt,
		w.UpdatedAt,
	).Scan(&w.CreatedAt, &w.UpdatedAt)
}

func (r *userWalletRepository) Update(ctx context.Context, w *entity.UserWallet) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	w.UpdatedAt = time.Now().UTC()
	const query = `
		UPDATE user_wallets
		SET tenant_id = $1, tenant_user_id = $2, network = $3, wallet_address = $4,
		    status = $5, verified_at = $6, is_default = $7, updated_at = $8
		WHERE id = $9
	`
	_, err := executor.Exec(ctx, query,
		w.TenantID,
		w.TenantUserID,
		w.Network,
		w.WalletAddress,
		w.Status,
		w.VerifiedAt,
		w.IsDefault,
		w.UpdatedAt,
		w.ID,
	)
	return err
}

// --- WalletOtpRepository ---

type walletOtpRepository struct {
	db database.DBTX
}

func NewWalletOtpRepository(db database.DBTX) WalletOtpRepository {
	return &walletOtpRepository{db: db}
}

func (r *walletOtpRepository) FindLatestActive(ctx context.Context, userWalletID uuid.UUID) (*entity.WalletOtp, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, user_wallet_id, otp_hash, expires_at, failed_attempts, used_at, created_at
		FROM wallet_otps
		WHERE user_wallet_id = $1 AND used_at IS NULL
		ORDER BY created_at DESC
		LIMIT 1
	`
	var o entity.WalletOtp
	err := executor.QueryRow(ctx, query, userWalletID).Scan(
		&o.ID,
		&o.UserWalletID,
		&o.OtpHash,
		&o.ExpiresAt,
		&o.FailedAttempts,
		&o.UsedAt,
		&o.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &o, nil
}

func (r *walletOtpRepository) Create(ctx context.Context, otp *entity.WalletOtp) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if otp.ID == uuid.Nil {
		otp.ID = uuid.New()
	}
	if otp.CreatedAt.IsZero() {
		otp.CreatedAt = time.Now().UTC()
	}

	const query = `
		INSERT INTO wallet_otps (id, user_wallet_id, otp_hash, expires_at, failed_attempts, used_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING created_at
	`
	return executor.QueryRow(ctx, query,
		otp.ID,
		otp.UserWalletID,
		otp.OtpHash,
		otp.ExpiresAt,
		otp.FailedAttempts,
		otp.UsedAt,
		otp.CreatedAt,
	).Scan(&otp.CreatedAt)
}

func (r *walletOtpRepository) Update(ctx context.Context, otp *entity.WalletOtp) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		UPDATE wallet_otps
		SET user_wallet_id = $1, otp_hash = $2, expires_at = $3, failed_attempts = $4, used_at = $5
		WHERE id = $6
	`
	_, err := executor.Exec(ctx, query,
		otp.UserWalletID,
		otp.OtpHash,
		otp.ExpiresAt,
		otp.FailedAttempts,
		otp.UsedAt,
		otp.ID,
	)
	return err
}

// --- UserRepository ---

type userRepository struct {
	db database.DBTX
}

func NewUserRepository(db database.DBTX) UserRepository {
	return &userRepository{db: db}
}

func (r *userRepository) FindByID(ctx context.Context, id uint64) (*entity.User, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, name, email, email_verified, status
		FROM users
		WHERE id = $1
		LIMIT 1
	`
	var user entity.User
	err := executor.QueryRow(ctx, query, id).Scan(
		&user.ID,
		&user.Name,
		&user.Email,
		&user.EmailVerified,
		&user.Status,
	)
	if err != nil {
		return nil, err
	}
	return &user, nil
}
