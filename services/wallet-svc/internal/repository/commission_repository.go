package repository

import (
	"context"
	"errors"
	"fmt"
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
	// FindTradeSlices reads who the given transactions paid; every existing transaction has an entry.
	FindTradeSlices(ctx context.Context, transactionIDs []uuid.UUID) (map[uuid.UUID]*TradeSlices, error)
	CreateCommissionTransactions(ctx context.Context, items []*entity.CommissionTransaction) error
	FindByTransactionID(ctx context.Context, transactionID uuid.UUID) ([]*entity.CommissionTransaction, error)
	FindOriginalCommissionTransactions(ctx context.Context, originalTxID uuid.UUID) ([]*entity.CommissionTransaction, error)
	GetDailyCommissionSums(ctx context.Context, tenantID, tenantUserID uuid.UUID, since time.Time) (map[string]decimal.Decimal, error)
	// ListPaidFlows sums the trades that paid the viewer by kind and, when byMember, by F1 and owner. It takes trades closed
	// since the given time (nil: all) with their clawbacks, whenever those came.
	ListPaidFlows(ctx context.Context, tenantID, viewerID uuid.UUID, since *time.Time, byMember bool) ([]entity.PaidFlow, error)
	// ListAgents names an F0's F1s with their current R1; the amounts are left at zero.
	ListAgents(ctx context.Context, tenantID, f0ID uuid.UUID) ([]dto.TopAgentDTO, error)
	// ListTraders names an F1's F2s and the given former ones; the amounts are left at zero.
	ListTraders(ctx context.Context, tenantID, f1ID uuid.UUID, formerIDs []uuid.UUID) ([]dto.TopTraderDTO, error)
	// GetSampleTicket is the latest trade of the tenant or, given an F1, of his F2s since they linked; "" without one.
	GetSampleTicket(ctx context.Context, tenantID uuid.UUID, f1ID *uuid.UUID) (string, error)
	// GetCurrentR2 is nil without a deal.
	GetCurrentR2(ctx context.Context, tenantID, f1ID uuid.UUID) (*decimal.Decimal, error)
	// FindLatestRecall is the last received clawback that took money from the member; "" without one.
	FindLatestRecall(ctx context.Context, tenantID, tenantUserID uuid.UUID) (ticket string, amount decimal.Decimal, err error)
	GetUnlinkedCount(ctx context.Context, tenantID uuid.UUID) (int, error)
	GetAccumulatedCommission(ctx context.Context, tenantID, tenantUserID uuid.UUID) (decimal.Decimal, error)
	GetPeriodCommissionSum(ctx context.Context, tenantID, tenantUserID uuid.UUID, from, to time.Time) (decimal.Decimal, error)
}

// TradeSlices is who one transaction paid.
type TradeSlices struct {
	Paid []*entity.CommissionTransaction
	// Recalled is what clawbacks took back per member, positive.
	Recalled map[uuid.UUID]decimal.Decimal
	// OwnerID is the trader, by his account when the trade came before he was known; nil for an unknown one.
	OwnerID *uuid.UUID
	// Linked reports whether the trader had an upline when the trade closed.
	Linked bool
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

var queryTradeSlices = `
	SELECT t.id, ` + tradeOwner + `,
	       COALESCE((SELECT p.role <> '` + entity.RoleF0 + `' AND p.parent_id IS NOT NULL AND date_trunc('second', p.since) <= t.close_time
	                 FROM (` + treePositionAt("t.tenant_user_id", "t.close_time") + `) p), FALSE),
	       s.recall, s.beneficiary_tenant_user_id, s.role, s.r1_used, s.r2_used, s.commission_amount, s.held
	FROM transactions t
	LEFT JOIN LATERAL (
		SELECT FALSE AS recall, ct.* FROM commission_transactions ct
		WHERE ct.transaction_id = t.id AND ct.status = '` + entity.CommissionStatusPosted + `'
		UNION ALL
		SELECT TRUE, ct.* FROM transactions c JOIN commission_transactions ct ON ct.transaction_id = c.id
		WHERE c.original_transaction_id = t.id AND c.type = '` + entity.TransactionTypeClawback + `' AND ct.status = '` + entity.CommissionStatusPosted + `'
	) s ON TRUE
	WHERE t.id = ANY($1)
`

func (r *commissionRepository) FindTradeSlices(ctx context.Context, transactionIDs []uuid.UUID) (map[uuid.UUID]*TradeSlices, error) {
	found := make(map[uuid.UUID]*TradeSlices, len(transactionIDs))
	if len(transactionIDs) == 0 {
		return found, nil
	}
	rows, err := database.ResolveExecutor(ctx, r.db, nil).Query(ctx, queryTradeSlices, transactionIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var owner, beneficiary *uuid.UUID
		var linked bool
		var recall, held *bool
		var role *string
		var amount, r1, r2 *decimal.Decimal
		if err := rows.Scan(&id, &owner, &linked, &recall, &beneficiary, &role, &r1, &r2, &amount, &held); err != nil {
			return nil, err
		}
		trade := found[id]
		if trade == nil {
			trade = &TradeSlices{Recalled: map[uuid.UUID]decimal.Decimal{}, OwnerID: owner, Linked: linked}
			found[id] = trade
		}
		switch {
		case beneficiary == nil: // it paid nobody
		case *recall:
			trade.Recalled[*beneficiary] = trade.Recalled[*beneficiary].Sub(*amount)
		default:
			trade.Paid = append(trade.Paid, &entity.CommissionTransaction{
				TransactionID: id, BeneficiaryTenantUserID: *beneficiary, Role: *role, R1Used: r1, R2Used: r2, CommissionAmount: *amount, Held: *held,
			})
		}
	}
	return found, rows.Err()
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

// queryPaidFlows starts from the viewer's own slices, so it reads only trades that paid him. The F1 of a trade is the one
// it paid; where it paid none, its owner's current branch counts from the link time on, like branchTrades. Clawbacks
// follow their trade, so a recall too small to reach every share still leaves the parts equal to the total. Master takes
// only the viewer's own slices: nobody may read another F0's.
const queryPaidFlows = `
	WITH paid AS (
		SELECT t.id, t.lots, o.id AS owner_id, a.id AS agent_id,
		       CASE WHEN o.id = $2 THEN '` + entity.FlowOwn + `'
		            WHEN mine.role = 'F0' AND mine.r1_used IS NULL THEN '` + entity.FlowUnsplit + `'
		            WHEN mine.role = 'F0' AND a.id = o.id THEN '` + entity.FlowAgentOwn + `'
		            ELSE '` + entity.FlowDownline + `' END AS kind
		FROM commission_transactions mine
		JOIN transactions t ON t.id = mine.transaction_id AND t.type = 'TRADE'
		LEFT JOIN trading_accounts ta ON ta.id = t.trading_account_id AND t.tenant_user_id IS NULL
		LEFT JOIN tenant_users o ON o.id = COALESCE(t.tenant_user_id, ta.tenant_user_id)
		LEFT JOIN commission_transactions f1 ON f1.transaction_id = t.id AND f1.role = 'F1' AND f1.status = 'POSTED'
		CROSS JOIN LATERAL (
			SELECT CASE WHEN f1.id IS NOT NULL THEN f1.beneficiary_tenant_user_id
			            WHEN t.close_time < date_trunc('second', o.linked_at) THEN NULL
			            WHEN o.role = 'F1' THEN o.id
			            ELSE o.parent_tenant_user_id END AS id
		) a
		WHERE mine.beneficiary_tenant_user_id = $2 AND mine.status = 'POSTED'
		  AND t.tenant_id = $1 AND t.close_time >= COALESCE($3::timestamptz, '-infinity')
	), leg AS (
		SELECT id AS transaction_id, TRUE AS original, paid.* FROM paid
		UNION ALL
		SELECT c.id, FALSE, paid.* FROM paid JOIN transactions c ON c.original_transaction_id = paid.id AND c.type = 'CLAWBACK'
	)
	SELECT l.kind, %s,
	       COUNT(*) FILTER (WHERE l.original AND s.beneficiary_tenant_user_id = $2),
	       COALESCE(SUM(l.lots) FILTER (WHERE l.original AND s.beneficiary_tenant_user_id = $2), 0),
	       SUM(s.commission_amount),
	       SUM(s.commission_amount) FILTER (WHERE s.role = 'F0' AND s.beneficiary_tenant_user_id = $2),
	       COALESCE(SUM(s.commission_amount) FILTER (WHERE s.role = 'F1'), 0),
	       COALESCE(SUM(s.commission_amount) FILTER (WHERE s.role = 'F2'), 0),
	       COALESCE(SUM(s.commission_amount) FILTER (WHERE s.beneficiary_tenant_user_id = $2), 0),
	       COALESCE(SUM(s.commission_amount) FILTER (WHERE l.original AND s.beneficiary_tenant_user_id = $2), 0),
	       COALESCE(SUM(s.commission_amount) FILTER (WHERE s.held AND s.beneficiary_tenant_user_id = $2), 0)
	FROM leg l
	JOIN commission_transactions s ON s.transaction_id = l.transaction_id AND s.status = 'POSTED'
	GROUP BY 1, 2, 3
`

func (r *commissionRepository) ListPaidFlows(ctx context.Context, tenantID, viewerID uuid.UUID, since *time.Time, byMember bool) ([]entity.PaidFlow, error) {
	return listPaidFlows(ctx, database.ResolveExecutor(ctx, r.db, nil), tenantID, viewerID, since, byMember)
}

// paidFlowsQuery puts the grouping into the text: as a parameter it would hide the number of groups from the planner.
func paidFlowsQuery(byMember bool) string {
	if byMember {
		return fmt.Sprintf(queryPaidFlows, "l.agent_id, l.owner_id")
	}
	return fmt.Sprintf(queryPaidFlows, "NULL::uuid, NULL::uuid")
}

func listPaidFlows(ctx context.Context, db database.DBTX, tenantID, viewerID uuid.UUID, since *time.Time, byMember bool) ([]entity.PaidFlow, error) {
	rows, err := db.Query(ctx, paidFlowsQuery(byMember), planForArguments, tenantID, viewerID, since)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (f entity.PaidFlow, err error) {
		err = row.Scan(&f.Kind, &f.AgentID, &f.OwnerID, &f.Trades, &f.Lots, &f.Total, &f.Master, &f.Agent, &f.Trader, &f.Mine, &f.Earned, &f.Held)
		f.Branch = f.Agent.Add(f.Trader)
		return f, err
	})
}

func (r *commissionRepository) ListAgents(ctx context.Context, tenantID, f0ID uuid.UUID) ([]dto.TopAgentDTO, error) {
	rows, err := database.ResolveExecutor(ctx, r.db, nil).Query(ctx, `
		SELECT tu.id, COALESCE(NULLIF(tu.display_name, ''), tu.external_user_uuid),
		       (SELECT rate FROM commission_agreements ca
		        WHERE ca.tenant_id = tu.tenant_id AND ca.parent_tenant_user_id = tu.parent_tenant_user_id AND ca.child_tenant_user_id = tu.id
		          AND ca.effective_from <= NOW() AND (ca.effective_to IS NULL OR ca.effective_to > NOW())
		        ORDER BY effective_from DESC LIMIT 1)
		FROM tenant_users tu
		WHERE tu.tenant_id = $1 AND tu.parent_tenant_user_id = $2 AND tu.role = 'F1'
		ORDER BY tu.created_at, tu.id
	`, tenantID, f0ID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (a dto.TopAgentDTO, err error) {
		var id uuid.UUID
		err = row.Scan(&id, &a.Name, &a.R1Rate)
		a.ID, a.Initials = id.String(), dto.Initials(a.Name)
		return a, err
	})
}

func (r *commissionRepository) ListTraders(ctx context.Context, tenantID, f1ID uuid.UUID, formerIDs []uuid.UUID) ([]dto.TopTraderDTO, error) {
	rows, err := database.ResolveExecutor(ctx, r.db, nil).Query(ctx, `
		SELECT tu.id, COALESCE(NULLIF(tu.display_name, ''), tu.external_user_uuid), tu.created_at >= NOW() - INTERVAL '30 days'
		FROM tenant_users tu
		WHERE tu.tenant_id = $1 AND ((tu.parent_tenant_user_id = $2 AND tu.role = 'F2') OR tu.id = ANY($3))
		ORDER BY tu.created_at, tu.id
	`, tenantID, f1ID, formerIDs)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (t dto.TopTraderDTO, err error) {
		var id uuid.UUID
		err = row.Scan(&id, &t.Name, &t.IsNew)
		t.ID, t.Initials = id.String(), dto.Initials(t.Name)
		return t, err
	})
}

func (r *commissionRepository) GetSampleTicket(ctx context.Context, tenantID uuid.UUID, f1ID *uuid.UUID) (ticket string, err error) {
	db := database.ResolveExecutor(ctx, r.db, nil)
	if f1ID == nil {
		err = db.QueryRow(ctx, `
			SELECT external_transaction_id FROM transactions WHERE tenant_id = $1 AND type = 'TRADE' ORDER BY close_time DESC LIMIT 1
		`, tenantID).Scan(&ticket)
	} else {
		// Only a trade the F1 may open: closed since its trader linked, and not split for an earlier F1.
		err = db.QueryRow(ctx, `
			SELECT t.external_transaction_id
			FROM tenant_users o
			JOIN trading_accounts ta ON ta.tenant_user_id = o.id
			JOIN transactions t ON t.trading_account_id = ta.id AND COALESCE(t.tenant_user_id, ta.tenant_user_id) = o.id
			WHERE t.tenant_id = $1 AND o.parent_tenant_user_id = $2 AND t.type = 'TRADE' AND t.close_time >= date_trunc('second', o.linked_at)
			  AND NOT EXISTS (SELECT 1 FROM commission_transactions x WHERE x.transaction_id = t.id AND x.role = 'F1' AND x.beneficiary_tenant_user_id <> $2)
			ORDER BY t.close_time DESC LIMIT 1
		`, tenantID, *f1ID).Scan(&ticket)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return ticket, err
}

func (r *commissionRepository) GetCurrentR2(ctx context.Context, tenantID, f1ID uuid.UUID) (rate *decimal.Decimal, err error) {
	err = database.ResolveExecutor(ctx, r.db, nil).QueryRow(ctx, `
		SELECT (SELECT rate FROM commission_agreements
		        WHERE tenant_id = $1 AND parent_tenant_user_id = $2 AND child_tenant_user_id IS NULL
		          AND effective_from <= NOW() AND (effective_to IS NULL OR effective_to > NOW())
		        ORDER BY effective_from DESC LIMIT 1)
	`, tenantID, f1ID).Scan(&rate)
	return rate, err
}

func (r *commissionRepository) FindLatestRecall(ctx context.Context, tenantID, tenantUserID uuid.UUID) (ticket string, amount decimal.Decimal, err error) {
	err = database.ResolveExecutor(ctx, r.db, nil).QueryRow(ctx, `
		SELECT t.external_transaction_id, ct.commission_amount
		FROM transactions t JOIN commission_transactions ct ON ct.transaction_id = t.id
		WHERE t.tenant_id = $1 AND t.type = 'CLAWBACK' AND ct.beneficiary_tenant_user_id = $2
		ORDER BY t.received_at DESC, t.id DESC LIMIT 1
	`, tenantID, tenantUserID).Scan(&ticket, &amount)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", decimal.Zero, nil
	}
	return ticket, amount, err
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
