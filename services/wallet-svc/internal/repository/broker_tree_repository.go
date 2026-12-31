package repository

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

const (
	// A row with a problem waits for another row to change, which is then new itself.
	queryTreeHasNewReports = `SELECT EXISTS (SELECT 1 FROM broker_clients WHERE tenant_id = $1 AND tier_pending AND tier_problem IS NULL)`

	// Whoever stands below a pending client is read too: his new tier decides whether they have an upline. Rows are locked in
	// the order broker-svc writes them. The OR keeps the planner, which knows nothing of a tenant's first report, from a nested
	// loop over all its clients.
	queryTreeLockReports = `
		SELECT external_client_id, COALESCE(display_name, ''), tier, COALESCE(parent_client_id, ''),
		       COALESCE(tier_since, tier_reported_at, reported_at), tier_pending, COALESCE(tier_problem, '')
		FROM broker_clients
		WHERE tenant_id = $1 AND tier IS NOT NULL AND (tier_pending OR parent_client_id IN (
			SELECT external_client_id FROM broker_clients WHERE tenant_id = $1 AND tier_pending))
		ORDER BY external_client_id COLLATE "C"
		FOR UPDATE
	`

	// Both ids are drawn first, so no large set has to be joined back.
	queryTreeCreateMembers = `
		WITH fresh AS MATERIALIZED (
			SELECT gen_random_uuid() AS id, nextval(pg_get_serial_sequence('users', 'id')) AS user_id, v.client_id, v.name
			FROM unnest($2::text[], $3::text[]) v(client_id, name)
			WHERE NOT EXISTS (SELECT 1 FROM tenant_users tu WHERE tu.tenant_id = $1 AND tu.external_user_uuid = v.client_id)
		), person AS (
			INSERT INTO users (id, name, email)
			SELECT user_id, COALESCE(NULLIF(name, ''), client_id), 'client.' || id || '` + contracts.UnclaimedEmailDomain + `' FROM fresh
		)
		INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, display_name, role, tree_path)
		SELECT id, $1, user_id, client_id, NULLIF(name, ''), '` + entity.RoleF2 + `', id::text
		FROM fresh
	`

	// The broker's name counts until the member signs in and brings his own.
	queryTreeRenameMembers = `
		UPDATE tenant_users tu SET display_name = v.name, updated_at = NOW()
		FROM unnest($2::text[], $3::text[]) v(client_id, name), users u
		WHERE tu.tenant_id = $1 AND tu.external_user_uuid = v.client_id AND v.name <> '' AND tu.display_name IS DISTINCT FROM v.name
		  AND u.id = tu.user_id AND u.email LIKE '%` + contracts.UnclaimedEmailDomain + `'
	`

	// The last column is since when an F1 has been one, under whichever F0; a move between F0s renews linked_at.
	// The LIMIT makes the report of each member one lookup by its whole key. As a plain join the planner, which knows nothing
	// of a tenant's first report, reads all its clients again for every member.
	queryTreeMembers = `
		SELECT tu.id, tu.external_user_uuid, tu.role, tu.parent_tenant_user_id, tu.linked_at,
		       CASE WHEN tu.role = '` + entity.RoleF2 + `' AND tu.linked_at IS NULL AND h.until IS NULL THEN NULL
		            ELSE COALESCE(GREATEST(tu.linked_at, h.until), tu.created_at) END,
		       bc.tier,
		       CASE WHEN tu.role = '` + entity.RoleF0 + `' THEN (
		            SELECT MAX(effective_to) FROM tree_history WHERE parent_tenant_user_id = tu.id AND role = '` + entity.RoleF1 + `') END,
		       CASE WHEN tu.role = '` + entity.RoleF1 + `' THEN COALESCE(
		            (SELECT MAX(effective_to) FROM tree_history WHERE tenant_user_id = tu.id AND role <> '` + entity.RoleF1 + `'),
		            (SELECT MIN(effective_from) FROM tree_history WHERE tenant_user_id = tu.id),
		            tu.linked_at) END
		FROM tenant_users tu
		CROSS JOIN LATERAL (SELECT MAX(effective_to) AS until FROM tree_history WHERE tenant_user_id = tu.id) h
		LEFT JOIN LATERAL (
			SELECT tier FROM broker_clients WHERE tenant_id = tu.tenant_id AND external_client_id = tu.external_user_uuid LIMIT 1
		) bc ON TRUE
		WHERE tu.tenant_id = $1
		  AND (tu.role IN ('` + entity.RoleF0 + `', '` + entity.RoleF1 + `') OR tu.external_user_uuid = ANY($2)
		       OR tu.parent_tenant_user_id IN (
		            SELECT id FROM tenant_users WHERE tenant_id = $1 AND role <> '` + entity.RoleF2 + `' AND external_user_uuid = ANY($3)))
	`

	queryTreeSaveProblems = `
		UPDATE broker_clients bc SET tier_pending = v.problem <> '', tier_problem = NULLIF(v.problem, '')
		FROM unnest($2::text[], $3::text[]) v(client_id, problem)
		WHERE bc.tenant_id = $1 AND bc.external_client_id = v.client_id
	`
)

// BrokerTreeRepository reads the tree the broker reported; everything but HasNew needs LockTree first.
type BrokerTreeRepository struct {
	db database.DBTX
}

func NewBrokerTreeRepository(db database.DBTX) *BrokerTreeRepository {
	return &BrokerTreeRepository{db: db}
}

// TenantsWithNew are the tenants HasNew is true for.
func (r *BrokerTreeRepository) TenantsWithNew(ctx context.Context) ([]uuid.UUID, error) {
	rows, err := database.ResolveExecutor(ctx, r.db, nil).Query(ctx,
		`SELECT DISTINCT tenant_id FROM broker_clients WHERE tier_pending AND tier_problem IS NULL`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// HasNew reports whether the broker placed or moved a client since the last sync; one indexed lookup.
func (r *BrokerTreeRepository) HasNew(ctx context.Context, tenantID uuid.UUID) (found bool, err error) {
	err = database.ResolveExecutor(ctx, r.db, nil).QueryRow(ctx, queryTreeHasNewReports, tenantID).Scan(&found)
	return found, err
}

// LockReports returns the reports to apply and those that depend on them, locked until the transaction ends.
func (r *BrokerTreeRepository) LockReports(ctx context.Context, tenantID uuid.UUID) ([]entity.TreeReport, error) {
	rows, err := database.ResolveExecutor(ctx, r.db, nil).Query(ctx, queryTreeLockReports, tenantID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[entity.TreeReport])
}

// CreateMembers adds a membership, outside the tree, for every client without one. He claims it when he signs in.
func (r *BrokerTreeRepository) CreateMembers(ctx context.Context, tenantID uuid.UUID, clientIDs, names []string) error {
	db := database.ResolveExecutor(ctx, r.db, nil)
	if _, err := db.Exec(ctx, queryTreeRenameMembers, tenantID, clientIDs, names); err != nil {
		return err
	}
	_, err := db.Exec(ctx, queryTreeCreateMembers, tenantID, clientIDs, names)
	return err
}

// Members returns the tenant's F0s and F1s, the named clients, and the F2s of those uplines who may stop being one.
func (r *BrokerTreeRepository) Members(ctx context.Context, tenantID uuid.UUID, clientIDs, leaving []string) ([]entity.TreeMember, error) {
	rows, err := database.ResolveExecutor(ctx, r.db, nil).Query(ctx, queryTreeMembers, tenantID, clientIDs, leaving)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[entity.TreeMember])
}

// SaveProblems stores what became of each report: empty is applied, anything else stays pending.
func (r *BrokerTreeRepository) SaveProblems(ctx context.Context, tenantID uuid.UUID, clientIDs, problems []string) error {
	_, err := database.ResolveExecutor(ctx, r.db, nil).Exec(ctx, queryTreeSaveProblems, tenantID, clientIDs, problems)
	return err
}
