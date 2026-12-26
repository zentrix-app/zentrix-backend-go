package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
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
	// GetTopAgents counts each F1's downline from its link time on, like LoadViewerIncome.
	GetTopAgents(ctx context.Context, tenantID, f0ID uuid.UUID) ([]dto.TopAgentDTO, error)
	GetTopTraders(ctx context.Context, tenantID, f1ID uuid.UUID) ([]dto.TopTraderDTO, error)
	// GetCommissionSplitF0 leaves out what an earlier F0 of the tenant earned.
	GetCommissionSplitF0(ctx context.Context, tenantID, viewerID uuid.UUID) (*dto.CommissionSplitDTO, error)
	// GetCommissionSplitF1 counts the F1's own commission and what their F2s earned since linking to them.
	GetCommissionSplitF1(ctx context.Context, tenantID, f1ID uuid.UUID) (*dto.CommissionSplitDTO, error)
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

func (r *commissionRepository) GetTopAgents(ctx context.Context, tenantID, f0ID uuid.UUID) ([]dto.TopAgentDTO, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	query := `
		SELECT 
			tu.id,
			COALESCE(NULLIF(tu.display_name, ''), tu.external_user_uuid),
			(SELECT rate FROM commission_agreements ca WHERE ca.tenant_id = tu.tenant_id AND ca.parent_tenant_user_id = tu.parent_tenant_user_id AND ca.child_tenant_user_id = tu.id AND ca.effective_from <= NOW() AND (ca.effective_to IS NULL OR ca.effective_to > NOW()) ORDER BY effective_from DESC LIMIT 1) as r1_rate,
			COALESCE((SELECT SUM(t.lots) FROM tenant_users c JOIN trading_accounts ta ON ta.tenant_user_id = c.id JOIN transactions t ON t.trading_account_id = ta.id WHERE c.parent_tenant_user_id = tu.id AND t.close_time >= date_trunc('second', c.linked_at)), 0) as total_lots,
			COALESCE((SELECT SUM(ct.commission_amount) FROM tenant_users c JOIN trading_accounts ta ON ta.tenant_user_id = c.id JOIN transactions t ON t.trading_account_id = ta.id JOIN commission_transactions ct ON ct.transaction_id = t.id WHERE c.parent_tenant_user_id = tu.id AND t.close_time >= date_trunc('second', c.linked_at) AND ct.beneficiary_tenant_user_id = $2 AND ct.status = 'POSTED'), 0) as keep_amount
		FROM tenant_users tu
		WHERE tu.tenant_id = $1
		  AND tu.parent_tenant_user_id = $2
		  AND tu.role = 'F1'
		ORDER BY keep_amount DESC;
	`
	rows, err := executor.Query(ctx, query, tenantID, f0ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var agents []dto.TopAgentDTO
	i := 0
	for rows.Next() {
		var id uuid.UUID
		var name string
		var r1Rate *decimal.Decimal
		var lots, keepAmount decimal.Decimal
		if err := rows.Scan(&id, &name, &r1Rate, &lots, &keepAmount); err != nil {
			return nil, err
		}
		agents = append(agents, dto.TopAgentDTO{
			ID:         id.String(),
			Name:       name,
			Initials:   dto.Initials(name),
			Tone:       (i % 5) + 1,
			R1Rate:     r1Rate,
			Lots:       lots,
			KeepAmount: keepAmount,
		})
		i++
	}
	return agents, rows.Err()
}

func (r *commissionRepository) GetTopTraders(ctx context.Context, tenantID, f1ID uuid.UUID) ([]dto.TopTraderDTO, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	query := `
		SELECT 
			tu.id,
			COALESCE(NULLIF(tu.display_name, ''), tu.external_user_uuid),
			COALESCE((SELECT SUM(t.lots) FROM transactions t JOIN trading_accounts ta ON t.trading_account_id = ta.id WHERE COALESCE(t.tenant_user_id, ta.tenant_user_id) = tu.id AND t.close_time >= date_trunc('second', tu.linked_at)), 0) as total_lots,
			COALESCE((SELECT SUM(ct.commission_amount) FROM commission_transactions ct JOIN transactions t ON t.id = ct.transaction_id WHERE ct.beneficiary_tenant_user_id = tu.id AND ct.status = 'POSTED' AND t.close_time >= date_trunc('second', tu.linked_at)), 0) as trader_amount,
			COALESCE((SELECT SUM(ct.commission_amount) FROM commission_transactions ct JOIN transactions t ON ct.transaction_id = t.id JOIN trading_accounts ta ON t.trading_account_id = ta.id WHERE ct.beneficiary_tenant_user_id = $2 AND ta.tenant_user_id = tu.id AND ct.status = 'POSTED'), 0) as keep_amount,
			(tu.created_at >= NOW() - INTERVAL '30 days') as is_new
		FROM tenant_users tu
		WHERE tu.tenant_id = $1
		  AND tu.parent_tenant_user_id = $2
		  AND tu.role = 'F2'
		ORDER BY total_lots DESC;
	`
	rows, err := executor.Query(ctx, query, tenantID, f1ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var traders []dto.TopTraderDTO
	i := 0
	for rows.Next() {
		var id uuid.UUID
		var name string
		var lots, traderAmount, keepAmount decimal.Decimal
		var isNew bool
		if err := rows.Scan(&id, &name, &lots, &traderAmount, &keepAmount, &isNew); err != nil {
			return nil, err
		}
		traders = append(traders, dto.TopTraderDTO{
			ID:           id.String(),
			Name:         name,
			Initials:     dto.Initials(name),
			Tone:         (i % 5) + 1,
			Lots:         lots,
			TraderAmount: traderAmount,
			KeepAmount:   keepAmount,
			IsNew:        isNew,
		})
		i++
	}
	return traders, rows.Err()
}

func (r *commissionRepository) GetCommissionSplitF0(ctx context.Context, tenantID, viewerID uuid.UUID) (*dto.CommissionSplitDTO, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	query := `
		SELECT 
			role,
			COUNT(DISTINCT beneficiary_tenant_user_id) as member_count,
			COALESCE(SUM(commission_amount), 0) as total_amount
		FROM commission_transactions
		WHERE tenant_id = $1 AND status = 'POSTED' AND (role <> 'F0' OR beneficiary_tenant_user_id = $2)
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

func (r *commissionRepository) GetCommissionSplitF1(ctx context.Context, tenantID, f1ID uuid.UUID) (*dto.CommissionSplitDTO, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var youAmount, tradersAmount decimal.Decimal
	var tradersCount int
	if err := executor.QueryRow(ctx, `
		SELECT (SELECT COALESCE(SUM(commission_amount), 0) FROM commission_transactions
		        WHERE tenant_id = $1 AND beneficiary_tenant_user_id = $2 AND status = 'POSTED'),
		       COALESCE(SUM(ct.commission_amount), 0), COUNT(DISTINCT o.id)
		FROM tenant_users o
		JOIN commission_transactions ct ON ct.beneficiary_tenant_user_id = o.id AND ct.role = 'F2' AND ct.status = 'POSTED'
		JOIN transactions t ON t.id = ct.transaction_id AND t.close_time >= date_trunc('second', o.linked_at)
		WHERE o.tenant_id = $1 AND o.parent_tenant_user_id = $2
	`, tenantID, f1ID).Scan(&youAmount, &tradersAmount, &tradersCount); err != nil {
		return nil, err
	}

	total := youAmount.Add(tradersAmount)
	youPct := decimal.Zero
	tradersPct := decimal.Zero
	if !total.IsZero() {
		youPct = youAmount.Div(total).Mul(decimal.NewFromInt(100)).Round(1)
		tradersPct = tradersAmount.Div(total).Mul(decimal.NewFromInt(100)).Round(1)
	}

	var r2Rate *decimal.Decimal
	if err := executor.QueryRow(ctx, `
		SELECT (SELECT rate FROM commission_agreements
		        WHERE tenant_id = $1 AND parent_tenant_user_id = $2 AND child_tenant_user_id IS NULL
		          AND effective_from <= NOW() AND (effective_to IS NULL OR effective_to > NOW())
		        ORDER BY effective_from DESC LIMIT 1)
	`, tenantID, f1ID).Scan(&r2Rate); err != nil {
		return nil, err
	}

	// Only a trade the F1 may open: closed since its trader linked.
	var sampleTicket string
	err := executor.QueryRow(ctx, `
		SELECT t.external_transaction_id
		FROM tenant_users o
		JOIN trading_accounts ta ON ta.tenant_user_id = o.id
		JOIN transactions t ON t.trading_account_id = ta.id AND COALESCE(t.tenant_user_id, ta.tenant_user_id) = o.id
		WHERE t.tenant_id = $1 AND o.parent_tenant_user_id = $2 AND t.type = 'TRADE' AND t.close_time >= date_trunc('second', o.linked_at)
		ORDER BY t.close_time DESC LIMIT 1
	`, tenantID, f1ID).Scan(&sampleTicket)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}

	return &dto.CommissionSplitDTO{
		Total:        total,
		Currency:     "USD",
		SampleTicket: sampleTicket,
		R2Rate:       r2Rate,
		You: dto.SplitPartDTO{
			Amount: youAmount,
			Pct:    youPct,
		},
		Traders: &dto.SplitPartDTO{
			Count:  tradersCount,
			Amount: tradersAmount,
			Pct:    tradersPct,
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
