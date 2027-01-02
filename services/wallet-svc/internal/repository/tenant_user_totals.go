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

	// queryOwnerTotals takes owners with the time their trades count from in $1 and $2 and the F1 above them in $5, members to
	// total commission for in $3, and in $4 the members whose commission is also wanted for their counted trades only.
	// Lots follow the account's owner, branch lots the trade's owner. A NULL time counts nothing.
	// A trade belongs to the F1 it was split under, even where the broker reported a move late or the trade waited for its
	// trader's place. Only one without an F1 goes by the time, and only when it paid the F0 the owner stands under now.
	// With $6 only trades split under that F0 count: he may not learn what his people did under another one.
	queryOwnerTotals = `
		WITH owner AS (
			SELECT o.id, o.since, o.agent, CASE WHEN a.role = 'F1' THEN a.parent_tenant_user_id ELSE a.id END AS master
			FROM unnest($1::uuid[], $2::timestamptz[], $5::uuid[]) AS o(id, since, agent)
			LEFT JOIN tenant_users a ON a.id = o.agent
		), account AS (
			SELECT ta.tenant_user_id AS id, SUM(t.lots) AS lots
			FROM trading_accounts ta JOIN transactions t ON t.trading_account_id = ta.id
			WHERE ta.tenant_user_id = ANY($1) AND t.type = 'TRADE' AND ($6::uuid IS NULL OR t.f0_tenant_user_id = $6)
			GROUP BY 1
		), unowned AS (
			SELECT o.id, SUM(t.lots) AS lots
			FROM trading_accounts ta JOIN transactions t ON t.trading_account_id = ta.id JOIN owner o ON o.id = ta.tenant_user_id
			WHERE ta.tenant_user_id = ANY($1) AND t.tenant_user_id IS NULL AND t.type = 'TRADE' AND (t.f1_tenant_user_id = o.agent
			       OR t.close_time >= o.since AND (o.agent IS NULL OR t.f1_tenant_user_id IS NULL AND t.f0_tenant_user_id = o.master))
			  AND ($6::uuid IS NULL OR t.f0_tenant_user_id = $6)
			GROUP BY 1
		), owned AS (
			SELECT o.id, SUM(t.lots) AS lots
			FROM transactions t JOIN owner o ON o.id = t.tenant_user_id
			WHERE t.tenant_user_id = ANY($1) AND t.type = 'TRADE' AND (t.f1_tenant_user_id = o.agent
			       OR t.close_time >= o.since AND (o.agent IS NULL OR t.f1_tenant_user_id IS NULL AND t.f0_tenant_user_id = o.master))
			  AND ($6::uuid IS NULL OR t.f0_tenant_user_id = $6)
			GROUP BY 1
		), earned AS (
			SELECT beneficiary_tenant_user_id AS id, SUM(commission_amount) AS amount
			FROM commission_transactions ct WHERE beneficiary_tenant_user_id = ANY($3) AND status = 'POSTED'
			  AND ($6::uuid IS NULL OR EXISTS (SELECT 1 FROM transactions t WHERE t.id = ct.transaction_id AND t.f0_tenant_user_id = $6))
			GROUP BY 1
		), counted AS (
			SELECT o.id, SUM(ct.commission_amount) AS amount
			FROM commission_transactions ct JOIN transactions t ON t.id = ct.transaction_id JOIN owner o ON o.id = ct.beneficiary_tenant_user_id
			WHERE ct.beneficiary_tenant_user_id = ANY($4) AND ct.status = 'POSTED' AND (t.f1_tenant_user_id = o.agent
			       OR t.close_time >= o.since AND (o.agent IS NULL OR t.f1_tenant_user_id IS NULL AND t.f0_tenant_user_id = o.master))
			  AND ($6::uuid IS NULL OR t.f0_tenant_user_id = $6)
			GROUP BY 1
		)
		SELECT o.id, COALESCE(a.lots, 0), COALESCE(u.lots, 0) + COALESCE(w.lots, 0), COALESCE(e.amount, 0), COALESCE(c.amount, 0)
		FROM owner o
		LEFT JOIN account a ON a.id = o.id
		LEFT JOIN unowned u ON u.id = o.id
		LEFT JOIN owned w ON w.id = o.id
		LEFT JOIN earned e ON e.id = o.id
		LEFT JOIN counted c ON c.id = o.id
	`

	// queryNodeIncome covers one set of trades per node in $3, all paid to the F0 in $2: those split under it and, where there was no F1, those
	// of the owners in $4, each for the node in $5 and from the time in $6 on. Clawbacks follow their trade.
	// Trades that name an owner and those that only have an account stay apart, so each part is planned for its own index.
	// IS NOT DISTINCT FROM keeps the tenant check from pulling in a tenant-wide index.
	queryNodeIncome = `
		WITH owner AS (
			SELECT * FROM unnest($4::uuid[], $5::uuid[], $6::timestamptz[]) AS o(id, node_id, since)
		), line AS (
			SELECT t.f1_tenant_user_id AS node_id, t.id, t.lots, t.rebate_usd - t.platform_fee_usd AS net
			FROM transactions t
			WHERE t.f1_tenant_user_id = ANY($3) AND t.f0_tenant_user_id = $2 AND t.tenant_id IS NOT DISTINCT FROM $1 AND t.type = 'TRADE'
			UNION ALL
			SELECT o.node_id, t.id, t.lots, t.rebate_usd - t.platform_fee_usd AS net
			FROM transactions t JOIN owner o ON o.id = t.tenant_user_id
			WHERE t.tenant_user_id = ANY($4) AND t.tenant_id IS NOT DISTINCT FROM $1 AND t.type = 'TRADE' AND t.status = 'PROCESSED'
			  AND t.close_time >= o.since AND t.f1_tenant_user_id IS NULL AND t.f0_tenant_user_id = $2
			UNION ALL
			SELECT o.node_id, t.id, t.lots, t.rebate_usd - t.platform_fee_usd AS net
			FROM trading_accounts ta JOIN transactions t ON t.trading_account_id = ta.id JOIN owner o ON o.id = ta.tenant_user_id
			WHERE ta.tenant_user_id = ANY($4) AND t.tenant_user_id IS NULL AND t.tenant_id IS NOT DISTINCT FROM $1 AND t.type = 'TRADE'
			  AND t.status = 'PROCESSED' AND t.close_time >= o.since AND t.f1_tenant_user_id IS NULL AND t.f0_tenant_user_id = $2
		), leg AS (
			SELECT * FROM line
			UNION ALL
			SELECT l.node_id, c.id, 0, c.rebate_usd - c.platform_fee_usd FROM line l JOIN transactions c ON c.original_transaction_id = l.id AND c.type = 'CLAWBACK'
		)
		SELECT node_id, COALESCE(SUM(lots), 0), COALESCE(SUM(rebate), 0), COALESCE(SUM(agent), 0), COALESCE(SUM(viewer), 0)
		FROM (
			SELECT node_id, SUM(lots) AS lots, SUM(net) AS rebate, NULL::numeric AS agent, NULL::numeric AS viewer
			FROM leg GROUP BY 1
			UNION ALL
			SELECT l.node_id, NULL, NULL, SUM(ct.commission_amount) FILTER (WHERE ct.role = 'F1'),
			       SUM(ct.commission_amount) FILTER (WHERE ct.beneficiary_tenant_user_id = $2)
			FROM leg l JOIN commission_transactions ct ON ct.transaction_id = l.id AND ct.status = 'POSTED'
			GROUP BY 1
		) x
		GROUP BY 1
	`
)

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

func (r *tenantUserRepository) LoadTotals(ctx context.Context, f0 *uuid.UUID, users ...*entity.TenantUser) error {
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
	var agents []*uuid.UUID
	for _, o := range found {
		if !wanted[o.id] && !f1s[*o.parentID] { // only an F1's totals include the members below
			continue
		}
		from, agent := o.linkedAt, o.parentID
		if o.role == entity.RoleF1 { // an F1's own trades count from the start
			from, agent = &always, nil
		}
		if wanted[o.id] && o.role == entity.RoleF2 {
			f2IDs = append(f2IDs, o.id)
		}
		owners, ownerIDs, since = append(owners, o), append(ownerIDs, o.id), append(since, from)
		agents = append(agents, agent)
	}

	rows, err := db.Query(ctx, queryOwnerTotals, planForArguments, ownerIDs, since, ids, f2IDs, agents, f0)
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

// LoadViewerIncome covers, for an F1, the trades that paid him as the F1 and, where no F1 was paid, his own and his current
// downline's since each linked. For anyone else it covers his own such trades; a node that never linked keeps all of them.
func (r *tenantUserRepository) LoadViewerIncome(ctx context.Context, f0 *entity.TenantUser, nodes ...*entity.TenantUser) error {
	if len(nodes) == 0 {
		return nil
	}
	db := database.ResolveExecutor(ctx, r.db, nil)
	wanted := make(map[uuid.UUID]bool, len(nodes))
	ids := make([]uuid.UUID, 0, len(nodes))
	for _, n := range nodes {
		if !wanted[n.ID] {
			wanted[n.ID] = true
			ids = append(ids, n.ID)
		}
	}
	found, err := treeOwners(ctx, db, ids)
	if err != nil {
		return err
	}
	var ownerIDs, nodeIDs []uuid.UUID
	var since []*time.Time
	count := func(o treeOwner, node uuid.UUID, from *time.Time) {
		ownerIDs, nodeIDs, since = append(ownerIDs, o.id), append(nodeIDs, node), append(since, from)
	}
	for _, o := range found {
		if o.tenantID != f0.TenantID {
			continue
		}
		if wanted[o.id] {
			from := o.linkedAt
			if from == nil {
				from = &always
			}
			count(o, o.id, from)
		}
		if o.parentID != nil && wanted[*o.parentID] && o.under(*o.parentID) {
			count(o, *o.parentID, o.linkedAt)
		}
	}

	rows, err := db.Query(ctx, queryNodeIncome, planForArguments, f0.TenantID, f0.ID, ids, ownerIDs, nodeIDs, since)
	if err != nil {
		return err
	}
	defer rows.Close()
	type income struct{ lots, rebate, agent, commission decimal.Decimal }
	byID := make(map[uuid.UUID]income, len(ids))
	for rows.Next() {
		var id uuid.UUID
		var in income
		if err := rows.Scan(&id, &in.lots, &in.rebate, &in.agent, &in.commission); err != nil {
			return err
		}
		byID[id] = in
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, n := range nodes {
		in := byID[n.ID] // no trades is a real zero
		n.ViewerCommission = &in.commission
		if n.Role == entity.RoleF1 {
			n.BranchRebate, n.TotalLots, n.TotalCommission = &in.rebate, in.lots, in.agent
		}
	}
	return nil
}

func (r *tenantUserRepository) LoadFlows(ctx context.Context, viewer *entity.TenantUser, nodes ...*entity.TenantUser) error {
	if len(nodes) == 0 {
		return nil
	}
	flows, err := listPaidFlows(ctx, database.ResolveExecutor(ctx, r.db, nil), viewer.TenantID, viewer.ID, nil, true)
	if err != nil {
		return err
	}
	byID := make(map[uuid.UUID]*entity.TenantUser, len(nodes))
	for _, n := range nodes {
		n.Flow = &entity.TradeFlow{}
		if viewer.Role == entity.RoleF0 {
			n.Flow.Master = &decimal.Zero
		}
		byID[n.ID] = n
	}
	for _, f := range flows {
		if f.AgentID != nil && byID[*f.AgentID] != nil {
			byID[*f.AgentID].Flow.Add(f.TradeFlow)
		}
		// An F1 is counted above, his own trades included.
		if f.OwnerID != nil && byID[*f.OwnerID] != nil && byID[*f.OwnerID].Role != entity.RoleF1 {
			byID[*f.OwnerID].Flow.Add(f.TradeFlow)
		}
	}
	return nil
}
