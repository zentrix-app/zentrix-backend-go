package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/tradesql"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

const (
	commissionColumns = `id, tenant_id, transaction_id, beneficiary_tenant_user_id, role,
		       r1_agreement_id, r2_agreement_id, r1_used, r2_used, base_amount,
		       commission_amount, currency, status, reversal_of_id, held, created_at`

	queryCommissionCreateTransactions = `
		INSERT INTO commission_transactions (` + commissionColumns + `)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
	`

	queryCommissionFindByTransactionID = `
		SELECT ` + commissionColumns + `
		FROM commission_transactions
		WHERE transaction_id = $1
	`

	queryCommissionFindOriginalTransactions = `
		SELECT ` + commissionColumns + `
		FROM commission_transactions
		WHERE transaction_id = $1 AND status = '` + entity.CommissionStatusPosted + `'
	`
)

type CommissionRepository interface {
	// SumSlices totals the slices these beneficiaries hold per transaction; a transaction without any is absent. An F0
	// slice counts only when it is the viewer's: he may have been the F0 before, and so may a member of his branch.
	SumSlices(ctx context.Context, viewerID uuid.UUID, transactionIDs, beneficiaryIDs []uuid.UUID) (map[uuid.UUID]decimal.Decimal, error)
	CreateCommissionTransactions(ctx context.Context, items []*entity.CommissionTransaction) error
	FindByTransactionID(ctx context.Context, transactionID uuid.UUID) ([]*entity.CommissionTransaction, error)
	FindOriginalCommissionTransactions(ctx context.Context, originalTxID uuid.UUID) ([]*entity.CommissionTransaction, error)
	GetDailyCommissionSums(ctx context.Context, tenantID, tenantUserID uuid.UUID, since time.Time) (map[string]decimal.Decimal, error)
	// GetEarnedSinceLink totals what each F2 earned as an F2 since linking; one who earned nothing is absent.
	GetEarnedSinceLink(ctx context.Context, f2IDs []uuid.UUID) (map[uuid.UUID]decimal.Decimal, error)
	// GetCommissionSplitF0 leaves out what an earlier F0 of the tenant earned.
	GetCommissionSplitF0(ctx context.Context, tenantID, viewerID uuid.UUID) (*dto.CommissionSplitDTO, error)
	GetUnlinkedCount(ctx context.Context, tenantID uuid.UUID) (int, error)
	GetAccumulatedCommission(ctx context.Context, tenantID, tenantUserID uuid.UUID) (decimal.Decimal, error)
	GetPeriodCommissionSum(ctx context.Context, tenantID, tenantUserID uuid.UUID, from, to time.Time) (decimal.Decimal, error)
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
			item.Held,
			item.CreatedAt,
		)
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *commissionRepository) FindByTransactionID(ctx context.Context, transactionID uuid.UUID) ([]*entity.CommissionTransaction, error) {
	return r.queryCommissions(ctx, queryCommissionFindByTransactionID, transactionID)
}

func (r *commissionRepository) queryCommissions(ctx context.Context, query string, transactionID uuid.UUID) ([]*entity.CommissionTransaction, error) {
	rows, err := database.ResolveExecutor(ctx, r.db, nil).Query(ctx, query, transactionID)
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
			&item.Held,
			&item.CreatedAt,
		); err != nil {
			return nil, err
		}
		items = append(items, &item)
	}
	return items, rows.Err()
}

func (r *commissionRepository) SumSlices(ctx context.Context, viewerID uuid.UUID, transactionIDs, beneficiaryIDs []uuid.UUID) (map[uuid.UUID]decimal.Decimal, error) {
	sums := make(map[uuid.UUID]decimal.Decimal, len(transactionIDs))
	if len(transactionIDs) == 0 || len(beneficiaryIDs) == 0 {
		return sums, nil
	}
	rows, err := database.ResolveExecutor(ctx, r.db, nil).Query(ctx, `
		SELECT transaction_id, SUM(commission_amount)
		FROM commission_transactions
		WHERE transaction_id = ANY($1) AND beneficiary_tenant_user_id = ANY($2) AND (role <> 'F0' OR beneficiary_tenant_user_id = $3)
		GROUP BY transaction_id
	`, transactionIDs, beneficiaryIDs, viewerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var amount decimal.Decimal
		if err := rows.Scan(&id, &amount); err != nil {
			return nil, err
		}
		sums[id] = amount
	}
	return sums, rows.Err()
}

func (r *commissionRepository) FindOriginalCommissionTransactions(ctx context.Context, originalTxID uuid.UUID) ([]*entity.CommissionTransaction, error) {
	return r.queryCommissions(ctx, queryCommissionFindOriginalTransactions, originalTxID)
}

func (r *commissionRepository) GetDailyCommissionSums(ctx context.Context, tenantID, tenantUserID uuid.UUID, since time.Time) (map[string]decimal.Decimal, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	query := `
		SELECT TO_CHAR(ct.created_at, 'YYYY-MM-DD') as day_str, COALESCE(SUM(ct.commission_amount), 0)
		FROM commission_transactions ct
		WHERE ct.tenant_id = $1 AND ct.beneficiary_tenant_user_id = $2 AND ct.status = 'POSTED' AND ct.created_at >= $3
		GROUP BY TO_CHAR(ct.created_at, 'YYYY-MM-DD')
		ORDER BY day_str ASC;
	`
	rows, err := executor.Query(ctx, query, tenantID, tenantUserID, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make(map[string]decimal.Decimal)
	for rows.Next() {
		var day string
		var amount decimal.Decimal
		if err := rows.Scan(&day, &amount); err != nil {
			return nil, err
		}
		result[day] = amount
	}
	return result, rows.Err()
}

func (r *commissionRepository) GetEarnedSinceLink(ctx context.Context, f2IDs []uuid.UUID) (map[uuid.UUID]decimal.Decimal, error) {
	earned := make(map[uuid.UUID]decimal.Decimal, len(f2IDs))
	if len(f2IDs) == 0 {
		return earned, nil
	}
	rows, err := database.ResolveExecutor(ctx, r.db, nil).Query(ctx, `
		SELECT o.id, SUM(ct.commission_amount)
		FROM tenant_users o
		JOIN commission_transactions ct ON ct.beneficiary_tenant_user_id = o.id AND ct.role = 'F2' AND ct.status = 'POSTED'
		JOIN transactions t ON t.id = ct.transaction_id AND `+tradesql.SinceLink("t", "o")+`
		WHERE o.id = ANY($1) AND ct.beneficiary_tenant_user_id = ANY($1)
		GROUP BY 1
	`, planForArguments, f2IDs)
	if err != nil {
		return nil, err
	}
	var id uuid.UUID
	var amount decimal.Decimal
	_, err = pgx.ForEachRow(rows, []any{&id, &amount}, func() error {
		earned[id] = amount
		return nil
	})
	return earned, err
}

func (r *commissionRepository) GetCommissionSplitF0(ctx context.Context, tenantID, viewerID uuid.UUID) (*dto.CommissionSplitDTO, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	// Grouped per member first: COUNT(DISTINCT) would sort every commission row of the tenant.
	query := `
		SELECT role, COUNT(*), SUM(amount)
		FROM (
			SELECT role, SUM(commission_amount) AS amount
			FROM commission_transactions
			WHERE tenant_id = $1 AND status = 'POSTED' AND (role <> 'F0' OR beneficiary_tenant_user_id = $2)
			GROUP BY role, beneficiary_tenant_user_id
		) member
		GROUP BY role;
	`
	rows, err := executor.Query(ctx, query, tenantID, viewerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var youAmount, f1Amount, f2Amount decimal.Decimal
	var f1Count, f2Count int
	for rows.Next() {
		var role string
		var count int
		var amount decimal.Decimal
		if err := rows.Scan(&role, &count, &amount); err != nil {
			return nil, err
		}
		switch role {
		case entity.RoleF0:
			youAmount = amount
		case entity.RoleF1:
			f1Amount = amount
			f1Count = count
		case entity.RoleF2:
			f2Amount = amount
			f2Count = count
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	total := youAmount.Add(f1Amount).Add(f2Amount)
	youPct := decimal.Zero
	f1Pct := decimal.Zero
	f2Pct := decimal.Zero
	if !total.IsZero() {
		youPct = youAmount.Div(total).Mul(decimal.NewFromInt(100)).Round(1)
		f1Pct = f1Amount.Div(total).Mul(decimal.NewFromInt(100)).Round(1)
		f2Pct = f2Amount.Div(total).Mul(decimal.NewFromInt(100)).Round(1)
	}

	var sampleTicket string
	err = executor.QueryRow(ctx, `SELECT external_transaction_id FROM transactions WHERE tenant_id = $1 AND type = 'TRADE' ORDER BY close_time DESC LIMIT 1`, tenantID).Scan(&sampleTicket)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}

	return &dto.CommissionSplitDTO{
		Total:        total,
		Currency:     "USD",
		SampleTicket: sampleTicket,
		You: dto.SplitPartDTO{
			Amount: youAmount,
			Pct:    youPct,
		},
		F1: &dto.SplitPartDTO{
			Count:  f1Count,
			Amount: f1Amount,
			Pct:    f1Pct,
		},
		F2: &dto.SplitPartDTO{
			Count:  f2Count,
			Amount: f2Amount,
			Pct:    f2Pct,
		},
	}, nil
}

func (r *commissionRepository) GetUnlinkedCount(ctx context.Context, tenantID uuid.UUID) (int, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var count int
	err := executor.QueryRow(ctx, `SELECT COUNT(*) FROM tenant_users WHERE tenant_id = $1 AND role = 'F2' AND parent_tenant_user_id IS NULL AND status = 'ACTIVE'`, tenantID).Scan(&count)
	return count, err
}

func (r *commissionRepository) GetAccumulatedCommission(ctx context.Context, tenantID, tenantUserID uuid.UUID) (decimal.Decimal, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	query := `
		SELECT COALESCE(SUM(commission_amount), 0)
		FROM commission_transactions
		WHERE tenant_id = $1 AND beneficiary_tenant_user_id = $2 AND status = 'POSTED';
	`
	var sum decimal.Decimal
	err := executor.QueryRow(ctx, query, tenantID, tenantUserID).Scan(&sum)
	return sum, err
}

func (r *commissionRepository) GetPeriodCommissionSum(ctx context.Context, tenantID, tenantUserID uuid.UUID, from, to time.Time) (decimal.Decimal, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	query := `
		SELECT COALESCE(SUM(commission_amount), 0)
		FROM commission_transactions
		WHERE tenant_id = $1 AND beneficiary_tenant_user_id = $2 AND status = 'POSTED'
		  AND created_at >= $3 AND created_at < $4;
	`
	var sum decimal.Decimal
	err := executor.QueryRow(ctx, query, tenantID, tenantUserID, from, to).Scan(&sum)
	return sum, err
}
