package repository

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

// Every trade has one owner: its own member, or the account's when it names none. The queries here total each owner once;
// Go then adds the owners of a branch, so a member under an F1 is not read again for that F1.
const (
	queryTreeOwners = `
		SELECT id, tenant_id, role, parent_tenant_user_id, date_trunc('second', linked_at)
		FROM tenant_users WHERE id = ANY($1) OR parent_tenant_user_id = ANY($1)
	`

	// queryOwnerTotals takes owners with the time their trades count from in $1 and $2, members to total commission for in $3,
	// and in $4 the members whose commission is also wanted for their counted trades only.
	// Lots follow the account's owner, branch lots the trade's owner. A NULL time counts nothing.
	queryOwnerTotals = `
		WITH owner AS (
			SELECT * FROM unnest($1::uuid[], $2::timestamptz[]) AS o(id, since)
		), account AS (
			SELECT o.id, SUM(t.lots) AS lots, SUM(t.lots) FILTER (WHERE t.tenant_user_id IS NULL AND t.close_time >= o.since) AS unowned
			FROM trading_accounts ta JOIN transactions t ON t.trading_account_id = ta.id JOIN owner o ON o.id = ta.tenant_user_id
			WHERE ta.tenant_user_id = ANY($1) AND t.type = 'TRADE'
			GROUP BY 1
		), owned AS (
			SELECT o.id, SUM(t.lots) FILTER (WHERE t.close_time >= o.since) AS lots
			FROM transactions t JOIN owner o ON o.id = t.tenant_user_id
			WHERE t.tenant_user_id = ANY($1) AND t.type = 'TRADE'
			GROUP BY 1
		), earned AS (
			SELECT beneficiary_tenant_user_id AS id, SUM(commission_amount) AS amount
			FROM commission_transactions WHERE beneficiary_tenant_user_id = ANY($3) AND status = 'POSTED'
			GROUP BY 1
		), counted AS (
			SELECT o.id, SUM(ct.commission_amount) FILTER (WHERE t.close_time >= o.since) AS amount
			FROM commission_transactions ct JOIN transactions t ON t.id = ct.transaction_id JOIN owner o ON o.id = ct.beneficiary_tenant_user_id
			WHERE ct.beneficiary_tenant_user_id = ANY($4) AND ct.status = 'POSTED'
			GROUP BY 1
		)
		SELECT o.id, COALESCE(a.lots, 0), COALESCE(a.unowned, 0) + COALESCE(w.lots, 0), COALESCE(e.amount, 0), COALESCE(c.amount, 0)
		FROM owner o
		LEFT JOIN account a ON a.id = o.id
		LEFT JOIN owned w ON w.id = o.id
		LEFT JOIN earned e ON e.id = o.id
		LEFT JOIN counted c ON c.id = o.id
	`

	// queryOwnerIncome totals, per owner in $3 and from the time in $4 on, the lots, the broker's rebate and what member $2 earned
	// from it. A clawback keeps the close time of its trade, so all of them count or none does. A member has at most one slice of
	// a trade, so the join never repeats one.
	// Trades that name an owner and those that only have an account stay apart, and the time bound is a FILTER: as one source with
	// a join condition the planner expects few rows and looks commission up trade by trade.
	// IS NOT DISTINCT FROM keeps the tenant check from pulling in a tenant-wide index.
	queryOwnerIncome = `
		WITH owner AS (
			SELECT * FROM unnest($3::uuid[], $4::timestamptz[]) AS o(id, since)
		), trade AS (
			SELECT t.tenant_user_id AS owner_id, t.id, t.close_time, t.lots, t.rebate_usd
			FROM transactions t
			WHERE t.tenant_user_id = ANY($3) AND t.tenant_id IS NOT DISTINCT FROM $1 AND t.status = 'PROCESSED'
			UNION ALL
			SELECT ta.tenant_user_id, t.id, t.close_time, t.lots, t.rebate_usd
			FROM trading_accounts ta JOIN transactions t ON t.trading_account_id = ta.id
			WHERE ta.tenant_user_id = ANY($3) AND t.tenant_user_id IS NULL AND t.tenant_id IS NOT DISTINCT FROM $1 AND t.status = 'PROCESSED'
		), kept AS (
			SELECT transaction_id, commission_amount FROM commission_transactions
			WHERE beneficiary_tenant_user_id = $2 AND status = 'POSTED'
		)
		SELECT o.id,
		       COALESCE(SUM(t.lots) FILTER (WHERE t.close_time >= o.since), 0),
		       COALESCE(SUM(t.rebate_usd) FILTER (WHERE t.close_time >= o.since), 0),
		       COALESCE(SUM(k.commission_amount) FILTER (WHERE t.close_time >= o.since), 0)
		FROM trade t JOIN owner o ON o.id = t.owner_id LEFT JOIN kept k ON k.transaction_id = t.id
		GROUP BY 1
	`
)

// TradeIncome is what the trades of one member brought since the member linked.
type TradeIncome struct {
	Lots   decimal.Decimal
	Rebate decimal.Decimal
	// Commission is the viewer's own part.
	Commission decimal.Decimal
}

// planForArguments plans a query for its own arguments every time: how many trades an owner has decides which index pays off,
// and the generic plan of a cached statement cannot know that.
const planForArguments = pgx.QueryExecModeCacheDescribe

// always is before every trade.
var always time.Time

type treeOwner struct {
	id, tenantID uuid.UUID
	role         string
	parentID     *uuid.UUID
	linkedAt     *time.Time
}

func (o *treeOwner) under(id uuid.UUID) bool {
	return o.parentID != nil && *o.parentID == id && o.id != id
}

// treeOwners reads the members and everyone directly below them.
func treeOwners(ctx context.Context, db database.DBTX, ids []uuid.UUID) ([]treeOwner, error) {
	rows, err := db.Query(ctx, queryTreeOwners, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (o treeOwner, err error) {
		err = row.Scan(&o.id, &o.tenantID, &o.role, &o.parentID, &o.linkedAt)
		return o, err
	})
}

type ownerTotals struct{ lots, branchLots, commission, countedCommission decimal.Decimal }

func (r *tenantUserRepository) LoadTotals(ctx context.Context, users ...*entity.TenantUser) error {
	if len(users) == 0 {
		return nil
	}
	db := database.ResolveExecutor(ctx, r.db, nil)
	wanted := make(map[uuid.UUID]bool, len(users))
	ids := make([]uuid.UUID, 0, len(users))
	for _, u := range users {
		if !wanted[u.ID] {
			wanted[u.ID] = true
			ids = append(ids, u.ID)
		}
	}
	found, err := treeOwners(ctx, db, ids)
	if err != nil {
		return err
	}
	f1s := make(map[uuid.UUID]bool)
	for _, o := range found {
		if wanted[o.id] && o.role == entity.RoleF1 {
			f1s[o.id] = true
		}
	}

	var owners []treeOwner
	var ownerIDs, f2IDs []uuid.UUID
	var since []*time.Time
	for _, o := range found {
		if !wanted[o.id] && !f1s[*o.parentID] { // only an F1's totals include the members below
			continue
		}
		from := o.linkedAt
		if o.role == entity.RoleF1 { // an F1's own trades count from the start
			from = &always
		}
		if wanted[o.id] && o.role == entity.RoleF2 {
			f2IDs = append(f2IDs, o.id)
		}
		owners, ownerIDs, since = append(owners, o), append(ownerIDs, o.id), append(since, from)
	}

	rows, err := db.Query(ctx, queryOwnerTotals, planForArguments, ownerIDs, since, ids, f2IDs)
	if err != nil {
		return err
	}
	defer rows.Close()
	totals := make(map[uuid.UUID]ownerTotals, len(owners))
	for rows.Next() {
		var id uuid.UUID
		var t ownerTotals
		if err := rows.Scan(&id, &t.lots, &t.branchLots, &t.commission, &t.countedCommission); err != nil {
			return err
		}
		totals[id] = t
	}
	if err := rows.Err(); err != nil {
		return err
	}

	sums := make(map[uuid.UUID]ownerTotals, len(ids))
	for _, o := range owners {
		if !wanted[o.id] {
			continue
		}
		t := totals[o.id]
		if o.role != entity.RoleF2 { // only an F2 can have earned under another F1
			t.countedCommission = t.commission
		}
		sums[o.id] = t
	}
	for _, o := range owners {
		if o.parentID == nil || !f1s[*o.parentID] || !o.under(*o.parentID) {
			continue
		}
		t := sums[*o.parentID]
		t.lots, t.branchLots = t.lots.Add(totals[o.id].lots), t.branchLots.Add(totals[o.id].branchLots)
		sums[*o.parentID] = t
	}
	for _, u := range users {
		if t, ok := sums[u.ID]; ok {
			u.TotalLots, u.BranchLots, u.TotalCommission, u.BranchCommission = t.lots, t.branchLots, t.commission, t.countedCommission
		}
	}
	return nil
}

// LoadViewerIncome covers, per node, its own trades and those of its downline, each owner from its link time on;
// a node that never linked keeps all of its own.
func (r *tenantUserRepository) LoadViewerIncome(ctx context.Context, f0 *entity.TenantUser, nodes ...*entity.TenantUser) error {
	if len(nodes) == 0 {
		return nil
	}
	db := database.ResolveExecutor(ctx, r.db, nil)
	ids := make([]uuid.UUID, len(nodes))
	for i, n := range nodes {
		ids[i] = n.ID
	}
	found, err := treeOwners(ctx, db, ids)
	if err != nil {
		return err
	}
	var owners []treeOwner
	var ownerIDs []uuid.UUID
	var since []*time.Time
	for _, o := range found {
		if o.tenantID != f0.TenantID {
			continue
		}
		from := o.linkedAt
		if from == nil {
			from = &always
		}
		owners, ownerIDs, since = append(owners, o), append(ownerIDs, o.id), append(since, from)
	}

	byOwner, err := incomeByOwner(ctx, db, f0, ownerIDs, since)
	if err != nil {
		return err
	}

	type income struct{ rebate, commission decimal.Decimal }
	below := make(map[uuid.UUID]income)
	for _, o := range owners {
		if o.parentID == nil || o.linkedAt == nil || !o.under(*o.parentID) {
			continue
		}
		in, own := below[*o.parentID], byOwner[o.id]
		below[*o.parentID] = income{in.rebate.Add(own.Rebate), in.commission.Add(own.Commission)}
	}
	for _, n := range nodes {
		own, rest := byOwner[n.ID], below[n.ID] // no trades is a real zero
		commission, rebate := own.Commission.Add(rest.commission), own.Rebate.Add(rest.rebate)
		n.ViewerCommission = &commission
		if n.Role == entity.RoleF1 {
			n.BranchRebate = &rebate
		}
	}
	return nil
}

func incomeByOwner(ctx context.Context, db database.DBTX, viewer *entity.TenantUser, ownerIDs []uuid.UUID, since []*time.Time) (map[uuid.UUID]TradeIncome, error) {
	rows, err := db.Query(ctx, queryOwnerIncome, planForArguments, viewer.TenantID, viewer.ID, ownerIDs, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byOwner := make(map[uuid.UUID]TradeIncome, len(ownerIDs))
	for rows.Next() {
		var id uuid.UUID
		var in TradeIncome
		if err := rows.Scan(&id, &in.Lots, &in.Rebate, &in.Commission); err != nil {
			return nil, err
		}
		byOwner[id] = in
	}
	return byOwner, rows.Err()
}

func (r *tenantUserRepository) IncomeFrom(ctx context.Context, viewer *entity.TenantUser, members []*entity.TenantUser) (map[uuid.UUID]TradeIncome, error) {
	if len(members) == 0 {
		return nil, nil
	}
	ids, since := make([]uuid.UUID, len(members)), make([]*time.Time, len(members))
	for i, m := range members {
		ids[i] = m.ID
		if m.LinkedAt != nil {
			linked := m.LinkedAt.Truncate(time.Second) // tradesql.SinceLink
			since[i] = &linked
		}
	}
	return incomeByOwner(ctx, database.ResolveExecutor(ctx, r.db, nil), viewer, ids, since)
}
