package repository

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

const (
	queryCommissionCreateTransactions = `
		INSERT INTO commission_transactions (
			id, tenant_id, transaction_id, beneficiary_tenant_user_id, role,
			r1_agreement_id, r2_agreement_id, r1_used, r2_used, base_amount,
			commission_amount, currency, status, reversal_of_id, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
	`

	queryCommissionFindByTransactionID = `
		SELECT id, tenant_id, transaction_id, beneficiary_tenant_user_id, role,
		       r1_agreement_id, r2_agreement_id, r1_used, r2_used, base_amount,
		       commission_amount, currency, status, reversal_of_id, created_at
		FROM commission_transactions
		WHERE transaction_id = $1
	`

	queryCommissionFindOriginalTransactions = `
		SELECT id, tenant_id, transaction_id, beneficiary_tenant_user_id, role,
		       r1_agreement_id, r2_agreement_id, r1_used, r2_used, base_amount,
		       commission_amount, currency, status, reversal_of_id, created_at
		FROM commission_transactions
		WHERE transaction_id = $1 AND status = '` + entity.CommissionStatusPosted + `'
	`
)

type CommissionRepository interface {
	CreateCommissionTransactions(ctx context.Context, items []*entity.CommissionTransaction) error
	FindByTransactionID(ctx context.Context, transactionID uuid.UUID) ([]*entity.CommissionTransaction, error)
	FindOriginalCommissionTransactions(ctx context.Context, originalTxID uuid.UUID) ([]*entity.CommissionTransaction, error)
}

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
	for _, item := range items {
		if item.ID == uuid.Nil {
			item.ID = uuid.New()
		}
		if item.CreatedAt.IsZero() {
			item.CreatedAt = now
		}
		_, err := executor.Exec(ctx, queryCommissionCreateTransactions,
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
	rows, err := executor.Query(ctx, queryCommissionFindByTransactionID, transactionID)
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
	rows, err := executor.Query(ctx, queryCommissionFindOriginalTransactions, originalTxID)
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
