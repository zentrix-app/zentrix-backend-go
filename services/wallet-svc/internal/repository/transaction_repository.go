package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

const (
	transactionColumns = `id, tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type,
		       original_transaction_id, symbol, lots, open_time, close_time, rebate_amount,
		       rebate_currency, rebate_usd, status, received_at, created_at, updated_at, settlement_id, clawback_reason`

	// transactionColumnsT is transactionColumns of the alias t.
	transactionColumnsT = `t.id, t.tenant_id, t.tenant_user_id, t.trading_account_id, t.external_transaction_id, t.type,
		       t.original_transaction_id, t.symbol, t.lots, t.open_time, t.close_time, t.rebate_amount,
		       t.rebate_currency, t.rebate_usd, t.status, t.received_at, t.created_at, t.updated_at, t.settlement_id, t.clawback_reason`

	queryTransactionFindByID = `
		SELECT ` + transactionColumns + `
		FROM transactions
		WHERE id = $1
		LIMIT 1
	`

	queryTransactionFindByExternalID = `
		SELECT ` + transactionColumns + `
		FROM transactions
		WHERE tenant_id = $1 AND external_transaction_id = $2
		LIMIT 1
	`

	queryTransactionFindForUpdate = queryTransactionFindByExternalID + ` FOR UPDATE`

	queryTransactionCreate = `
		INSERT INTO transactions (` + transactionColumns + `)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20)
		ON CONFLICT (tenant_id, external_transaction_id) DO NOTHING
		RETURNING received_at, created_at, updated_at
	`

	queryTransactionSumClawbackUsd = `
		SELECT COALESCE(SUM(-rebate_usd), 0)
		FROM transactions
		WHERE original_transaction_id = $1 AND type = $2
	`

	queryTransactionUpdateStatus = `
		UPDATE transactions
		SET status = $1, updated_at = $2
		WHERE id = $3
	`

	queryTransactionListClawbacks = `
		SELECT ` + transactionColumns + `
		FROM transactions
		WHERE tenant_id = $1 AND original_transaction_id = $2 AND type = 'CLAWBACK'
		ORDER BY received_at, id
	`

	queryTransactionListByTenant = `
		SELECT ` + transactionColumns + `
		FROM transactions
		WHERE tenant_id = $1
		ORDER BY close_time DESC
		LIMIT $2 OFFSET $3
	`

	queryTransactionListByTenantUser = `
		SELECT ` + transactionColumns + `
		FROM transactions
		WHERE tenant_id = $1 AND (tenant_user_id = $2 OR trading_account_id IN (
			SELECT id FROM trading_accounts WHERE tenant_user_id = $2
		))
		ORDER BY close_time DESC
		LIMIT $3 OFFSET $4
	`

	// branchTradeScope: the viewer's own trades, plus a downline's trades closed from their link time on
	// (user-spec section 2, same whole-second rule as calculateTradeSplit).
	branchTradeScope = `
		FROM transactions t
		LEFT JOIN trading_accounts ta ON ta.id = t.trading_account_id
		JOIN tenant_users o ON o.id = COALESCE(t.tenant_user_id, ta.tenant_user_id)
		WHERE t.tenant_id = $1 AND o.id = ANY($3)
		  AND (o.id = $2 OR t.close_time >= date_trunc('second', o.linked_at))
	`

	queryTransactionListByDownlines = `
		SELECT ` + transactionColumnsT + branchTradeScope + `
		ORDER BY t.close_time DESC
		LIMIT $4 OFFSET $5
	`

	queryTransactionPeriodVolumeSumByUsers = `
		SELECT COALESCE(SUM(t.lots), 0)
	` + branchTradeScope + `
		  AND t.type = 'TRADE' AND t.close_time >= $4 AND t.close_time < $5
	`

	// tradeOwner is the member a trade belongs to, for a query that does not join trading_accounts.
	tradeOwner = `COALESCE(t.tenant_user_id, (SELECT tenant_user_id FROM trading_accounts WHERE id = t.trading_account_id))`

	// A recall keeps the close time of its trade, so only received_at tells when it happened.
	queryTransactionNetworkReport = `
		SELECT COUNT(*),
			COUNT(*) FILTER (WHERE tu.id IN (
				SELECT ` + tradeOwner + ` FROM transactions t
				WHERE t.tenant_id = $1 AND t.type = 'TRADE' AND t.close_time >= $2 AND t.close_time < $3
			)),
			(SELECT COALESCE(SUM(-rebate_usd), 0) FROM transactions
			 WHERE tenant_id = $1 AND type = 'CLAWBACK' AND received_at >= $2 AND received_at < $3)
		FROM tenant_users tu
		WHERE tu.tenant_id = $1 AND tu.role = 'F2' AND tu.status = 'ACTIVE'
	`

	queryGetTradingAccountNumber = `
		SELECT COALESCE((SELECT account_number FROM trading_accounts WHERE id = $1 LIMIT 1), '')
	`
)

// Building a settlement and recalling a trade of the same tenant exclude each other: otherwise a settlement could take a
// trade without the recall being committed, and release more than is held.
const settlementLockKey = `hashtextextended('broker-settlement:' || $1::uuid::text, 0)`

// TransactionListFilter holds optional query filters for paginated trade listing.
type TransactionListFilter struct {
	Type   string
	Status string
	Symbol string
	// Search matches part of the ticket, symbol, account number or the owner's displayed name.
	Search string
	// TraderID keeps the trades one member owns.
	TraderID *uuid.UUID
	// AgentID keeps an F1's own trades and its downline's since they linked, the rule of branchTradeScope.
	AgentID *uuid.UUID
	Account string
	From    *time.Time
	To      *time.Time
	// BranchViewer hides a downline's trades closed before it linked, the rule of branchTradeScope; nil shows them all.
	BranchViewer *uuid.UUID
}

// TransactionWithAccount pairs a Transaction with its trading account number to avoid N+1 lookups.
type TransactionWithAccount struct {
	Transaction          *entity.Transaction
	TradingAccountNumber string
}

type TransactionRepository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*entity.Transaction, error)
	FindByExternalID(ctx context.Context, tenantID uuid.UUID, externalID string) (*entity.Transaction, error)
	// FindByExternalIDForUpdate locks the row until commit, so recalls of one trade run one at a time.
	FindByExternalIDForUpdate(ctx context.Context, tenantID uuid.UUID, externalID string) (*entity.Transaction, error)
	// LockRecalls keeps new settlements of the tenant out until commit; call it before locking the trade.
	LockRecalls(ctx context.Context, tenantID uuid.UUID) error
	// LockSettlement locks a settlement until commit, so it is not released meanwhile.
	LockSettlement(ctx context.Context, settlementID uuid.UUID) error
	// ListClawbacks returns every recall of a trade, oldest first.
	ListClawbacks(ctx context.Context, tenantID uuid.UUID, originalID uuid.UUID) ([]*entity.Transaction, error)
	ListByTenant(ctx context.Context, tenantID uuid.UUID, limit, offset int) ([]*entity.Transaction, error)
	// ListByDownlines lists the same trades GetPeriodVolumeSumByUsers counts, plus clawbacks.
	ListByDownlines(ctx context.Context, tenantID, viewerID uuid.UUID, scopeUserIDs []uuid.UUID, limit, offset int) ([]*entity.Transaction, error)
	ListByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID, limit, offset int) ([]*entity.Transaction, error)
	ListTradesFiltered(ctx context.Context, tenantID uuid.UUID, scopeUserIDs []uuid.UUID, allTenant bool, filter TransactionListFilter, limit, offset int) ([]*TransactionWithAccount, int64, error)
	GetTradingAccountNumber(ctx context.Context, tradingAccountID uuid.UUID) (string, error)
	// GetBroker returns the code and display name of the tenant.
	GetBroker(ctx context.Context, tenantID uuid.UUID) (code, name string, err error)
	// Create returns ErrTransactionExists when the external id is taken; the surrounding transaction stays usable.
	Create(ctx context.Context, tx *entity.Transaction) error
	// SumClawbackUsd returns the USD already recalled from an original trade (positive).
	SumClawbackUsd(ctx context.Context, originalTxID uuid.UUID) (decimal.Decimal, error)
	UpdateStatus(ctx context.Context, id uuid.UUID, status string) error
	GetPeriodVolumeSum(ctx context.Context, tenantID uuid.UUID, from, to time.Time) (decimal.Decimal, error)
	// GetPeriodVolumeSumByUsers sums the lots a viewer may count: their own, and a downline's since it linked.
	GetPeriodVolumeSumByUsers(ctx context.Context, tenantID, viewerID uuid.UUID, tenantUserIDs []uuid.UUID, from, to time.Time) (decimal.Decimal, error)
	GetNetworkReport(ctx context.Context, tenantID uuid.UUID, from, to time.Time) (*dto.NetworkReportDTO, error)
}

type transactionRepository struct {
	db database.DBTX
}

func NewTransactionRepository(db database.DBTX) TransactionRepository {
	return &transactionRepository{db: db}
}

// transactionDest lists the scan targets of transactionColumns.
func transactionDest(tx *entity.Transaction) []any {
	return []any{
		&tx.ID, &tx.TenantID, &tx.TenantUserID, &tx.TradingAccountID, &tx.ExternalTransactionID, &tx.Type,
		&tx.OriginalTransactionID, &tx.Symbol, &tx.Lots, &tx.OpenTime, &tx.CloseTime, &tx.RebateAmount,
		&tx.RebateCurrency, &tx.RebateUsd, &tx.Status, &tx.ReceivedAt, &tx.CreatedAt, &tx.UpdatedAt, &tx.SettlementID, &tx.ClawbackReason,
	}
}

func scanTransactionRow(row pgx.Row) (*entity.Transaction, error) {
	var tx entity.Transaction
	if err := row.Scan(transactionDest(&tx)...); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTransactionNotFound
		}
		return nil, err
	}
	return &tx, nil
}

func scanTransactionRows(rows pgx.Rows) ([]*entity.Transaction, error) {
	defer rows.Close()
	var list []*entity.Transaction
	for rows.Next() {
		var tx entity.Transaction
		if err := rows.Scan(transactionDest(&tx)...); err != nil {
			return nil, err
		}
		list = append(list, &tx)
	}
	return list, rows.Err()
}

func (r *transactionRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.Transaction, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	return scanTransactionRow(executor.QueryRow(ctx, queryTransactionFindByID, id))
}

func (r *transactionRepository) FindByExternalID(ctx context.Context, tenantID uuid.UUID, externalID string) (*entity.Transaction, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	return scanTransactionRow(executor.QueryRow(ctx, queryTransactionFindByExternalID, tenantID, externalID))
}

func (r *transactionRepository) FindByExternalIDForUpdate(ctx context.Context, tenantID uuid.UUID, externalID string) (*entity.Transaction, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	return scanTransactionRow(executor.QueryRow(ctx, queryTransactionFindForUpdate, tenantID, externalID))
}

func (r *transactionRepository) LockRecalls(ctx context.Context, tenantID uuid.UUID) error {
	_, err := database.ResolveExecutor(ctx, r.db, nil).Exec(ctx, `SELECT pg_advisory_xact_lock_shared(`+settlementLockKey+`)`, tenantID)
	return err
}

func (r *transactionRepository) LockSettlement(ctx context.Context, settlementID uuid.UUID) error {
	_, err := database.ResolveExecutor(ctx, r.db, nil).Exec(ctx, querySettlementLock, settlementID)
	return err
}

func (r *transactionRepository) ListClawbacks(ctx context.Context, tenantID uuid.UUID, originalID uuid.UUID) ([]*entity.Transaction, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	rows, err := executor.Query(ctx, queryTransactionListClawbacks, tenantID, originalID)
	if err != nil {
		return nil, err
	}
	return scanTransactionRows(rows)
}

func (r *transactionRepository) ListByTenant(ctx context.Context, tenantID uuid.UUID, limit, offset int) ([]*entity.Transaction, error) {
	limit, offset = response.NormalizeLimitOffset(limit, offset, 20, 100)
	executor := database.ResolveExecutor(ctx, r.db, nil)
	rows, err := executor.Query(ctx, queryTransactionListByTenant, tenantID, limit, offset)
	if err != nil {
		return nil, err
	}
	return scanTransactionRows(rows)
}

func (r *transactionRepository) ListByDownlines(ctx context.Context, tenantID, viewerID uuid.UUID, scopeUserIDs []uuid.UUID, limit, offset int) ([]*entity.Transaction, error) {
	limit, offset = response.NormalizeLimitOffset(limit, offset, 20, 100)
	executor := database.ResolveExecutor(ctx, r.db, nil)
	rows, err := executor.Query(ctx, queryTransactionListByDownlines, tenantID, viewerID, scopeUserIDs, limit, offset)
	if err != nil {
		return nil, err
	}
	return scanTransactionRows(rows)
}

func (r *transactionRepository) ListByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID, limit, offset int) ([]*entity.Transaction, error) {
	limit, offset = response.NormalizeLimitOffset(limit, offset, 20, 100)
	executor := database.ResolveExecutor(ctx, r.db, nil)
	rows, err := executor.Query(ctx, queryTransactionListByTenantUser, tenantID, tenantUserID, limit, offset)
	if err != nil {
		return nil, err
	}
	return scanTransactionRows(rows)
}

func (r *transactionRepository) GetTradingAccountNumber(ctx context.Context, tradingAccountID uuid.UUID) (string, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var accountNum string
	err := executor.QueryRow(ctx, queryGetTradingAccountNumber, tradingAccountID).Scan(&accountNum)
	return accountNum, err
}

func (r *transactionRepository) GetBroker(ctx context.Context, tenantID uuid.UUID) (code, name string, err error) {
	err = database.ResolveExecutor(ctx, r.db, nil).QueryRow(ctx, `SELECT code, name FROM tenants WHERE id = $1`, tenantID).Scan(&code, &name)
	return code, name, err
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

	err := executor.QueryRow(ctx, queryTransactionCreate,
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
		tx.SettlementID,
		tx.ClawbackReason,
	).Scan(&tx.ReceivedAt, &tx.CreatedAt, &tx.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrTransactionExists
	}
	return err
}

func (r *transactionRepository) SumClawbackUsd(ctx context.Context, originalTxID uuid.UUID) (decimal.Decimal, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var total decimal.Decimal
	err := executor.QueryRow(ctx, queryTransactionSumClawbackUsd, originalTxID, entity.TransactionTypeClawback).Scan(&total)
	if err != nil {
		return decimal.Zero, err
	}
	return total, nil
}

func (r *transactionRepository) UpdateStatus(ctx context.Context, id uuid.UUID, status string) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	_, err := executor.Exec(ctx, queryTransactionUpdateStatus, status, time.Now().UTC(), id)
	return err
}

func (r *transactionRepository) GetPeriodVolumeSum(ctx context.Context, tenantID uuid.UUID, from, to time.Time) (decimal.Decimal, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	query := `
		SELECT COALESCE(SUM(lots), 0)
		FROM transactions
		WHERE tenant_id = $1 AND type = 'TRADE' AND close_time >= $2 AND close_time < $3;
	`
	var sum decimal.Decimal
	err := executor.QueryRow(ctx, query, tenantID, from, to).Scan(&sum)
	return sum, err
}

func (r *transactionRepository) GetPeriodVolumeSumByUsers(ctx context.Context, tenantID, viewerID uuid.UUID, tenantUserIDs []uuid.UUID, from, to time.Time) (decimal.Decimal, error) {
	if len(tenantUserIDs) == 0 {
		return decimal.Zero, nil
	}
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var sum decimal.Decimal
	err := executor.QueryRow(ctx, queryTransactionPeriodVolumeSumByUsers, tenantID, viewerID, tenantUserIDs, from, to).Scan(&sum)
	return sum, err
}

func (r *transactionRepository) GetNetworkReport(ctx context.Context, tenantID uuid.UUID, from, to time.Time) (*dto.NetworkReportDTO, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var out dto.NetworkReportDTO
	err := executor.QueryRow(ctx, queryTransactionNetworkReport, tenantID, from, to).Scan(&out.Traders, &out.ActiveTraders, &out.ClawbackAmount)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (r *transactionRepository) ListTradesFiltered(
	ctx context.Context,
	tenantID uuid.UUID,
	scopeUserIDs []uuid.UUID,
	allTenant bool,
	filter TransactionListFilter,
	limit, offset int,
) ([]*TransactionWithAccount, int64, error) {
	if !allTenant && len(scopeUserIDs) == 0 {
		return []*TransactionWithAccount{}, 0, nil
	}
	limit, offset = response.NormalizeLimitOffset(limit, offset, 20, 100)

	whereClause, args := buildTransactionFilterWhere(tenantID, scopeUserIDs, allTenant, filter)
	executor := database.ResolveExecutor(ctx, r.db, nil)

	countQuery := "SELECT COUNT(*) FROM transactions t " + whereClause
	var total int64
	if err := executor.QueryRow(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []*TransactionWithAccount{}, 0, nil
	}

	limitIdx := len(args) + 1
	offsetIdx := len(args) + 2
	listQuery := fmt.Sprintf(`
		SELECT `+transactionColumnsT+`,
		       COALESCE(ta.account_number, '')
		FROM transactions t
		LEFT JOIN trading_accounts ta ON ta.id = t.trading_account_id
		%s
		ORDER BY t.close_time DESC, t.id DESC
		LIMIT $%d OFFSET $%d
	`, whereClause, limitIdx, offsetIdx)

	listArgs := append(args, limit, offset)
	rows, err := executor.Query(ctx, listQuery, listArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var result []*TransactionWithAccount
	for rows.Next() {
		var tx entity.Transaction
		var accountNum string
		if err := rows.Scan(append(transactionDest(&tx), &accountNum)...); err != nil {
			return nil, 0, err
		}
		result = append(result, &TransactionWithAccount{
			Transaction:          &tx,
			TradingAccountNumber: accountNum,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return result, total, nil
}

// likeEscaper makes user text literal in an ILIKE pattern.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func buildTransactionFilterWhere(
	tenantID uuid.UUID,
	scopeUserIDs []uuid.UUID,
	allTenant bool,
	filter TransactionListFilter,
) (string, []any) {
	clauses := []string{"t.tenant_id = $1"}
	args := []any{tenantID}

	if !allTenant {
		idx := len(args) + 1
		if len(scopeUserIDs) == 1 {
			clauses = append(clauses, fmt.Sprintf(
				"(t.tenant_user_id = $%d OR t.trading_account_id IN (SELECT id FROM trading_accounts WHERE tenant_user_id = $%d))",
				idx, idx,
			))
			args = append(args, scopeUserIDs[0])
		} else {
			clauses = append(clauses, fmt.Sprintf(
				"(t.tenant_user_id = ANY($%d) OR t.trading_account_id IN (SELECT id FROM trading_accounts WHERE tenant_user_id = ANY($%d)))",
				idx, idx,
			))
			args = append(args, scopeUserIDs)
		}
	}
	if filter.BranchViewer != nil {
		args = append(args, *filter.BranchViewer)
		clauses = append(clauses, fmt.Sprintf(`EXISTS (
			SELECT 1 FROM tenant_users o
			WHERE o.id = `+tradeOwner+`
			  AND (o.id = $%d OR t.close_time >= date_trunc('second', o.linked_at)))`, len(args)))
	}

	if filter.Type != "" {
		args = append(args, strings.ToUpper(filter.Type))
		clauses = append(clauses, fmt.Sprintf("t.type = $%d", len(args)))
	}
	if filter.Status != "" {
		args = append(args, strings.ToUpper(filter.Status))
		clauses = append(clauses, fmt.Sprintf("t.status = $%d", len(args)))
	}
	if filter.Symbol != "" {
		args = append(args, strings.ToUpper(filter.Symbol))
		clauses = append(clauses, fmt.Sprintf("UPPER(t.symbol) = $%d", len(args)))
	}
	if filter.Search != "" {
		args = append(args, "%"+likeEscaper.Replace(filter.Search)+"%")
		clauses = append(clauses, fmt.Sprintf(`(t.external_transaction_id ILIKE $%[1]d OR t.symbol ILIKE $%[1]d
			OR t.trading_account_id IN (SELECT id FROM trading_accounts WHERE tenant_id = $1 AND account_number ILIKE $%[1]d)
			OR `+tradeOwner+` IN (
				SELECT o.id FROM tenant_users o JOIN users u ON u.id = o.user_id
				WHERE o.tenant_id = $1 AND COALESCE(NULLIF(u.name, ''), u.email) ILIKE $%[1]d))`, len(args)))
	}
	if filter.TraderID != nil {
		args = append(args, *filter.TraderID)
		// tradeOwner spelled out so both owner indexes apply
		clauses = append(clauses, fmt.Sprintf(`(t.tenant_user_id = $%[1]d OR (t.tenant_user_id IS NULL
			AND t.trading_account_id IN (SELECT id FROM trading_accounts WHERE tenant_user_id = $%[1]d)))`, len(args)))
	}
	if filter.AgentID != nil {
		args = append(args, *filter.AgentID)
		clauses = append(clauses, fmt.Sprintf(`EXISTS (
			SELECT 1 FROM tenant_users o
			WHERE o.id = `+tradeOwner+`
			  AND (o.id = $%[1]d OR (o.parent_tenant_user_id = $%[1]d AND t.close_time >= date_trunc('second', o.linked_at))))`, len(args)))
	}
	if filter.Account != "" {
		args = append(args, filter.Account)
		clauses = append(clauses, fmt.Sprintf(
			"t.trading_account_id IN (SELECT id FROM trading_accounts WHERE tenant_id = $1 AND account_number = $%d)", len(args)))
	}
	if filter.From != nil {
		args = append(args, *filter.From)
		clauses = append(clauses, fmt.Sprintf("t.close_time >= $%d", len(args)))
	}
	if filter.To != nil {
		args = append(args, *filter.To)
		clauses = append(clauses, fmt.Sprintf("t.close_time < $%d", len(args)))
	}

	return "WHERE " + strings.Join(clauses, " AND "), args
}
