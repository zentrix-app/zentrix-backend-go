package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

// treeChangeReason is the history's reason: only the broker's data changes the tree.
const treeChangeReason = "Dữ liệu tuyến của sàn"

const (
	queryTreeLock       = `SELECT pg_advisory_xact_lock(hashtext('wallet.tree'), hashtext($1::uuid::text))`
	queryTreeLockShared = `SELECT pg_advisory_xact_lock_shared(hashtext('wallet.tree'), hashtext($1::uuid::text))`

	// treeHistoryInsert closes the current position of the members it is given: v(id, until). A later change starts where the
	// member's previous row ended; a position that never lasted leaves no row.
	treeHistoryInsert = `
		INSERT INTO tree_history (tenant_id, tenant_user_id, role, parent_tenant_user_id, effective_from, effective_to, reason)
		SELECT tu.tenant_id, tu.id, tu.role, tu.parent_tenant_user_id, s.since, v.until, '` + treeChangeReason + `'
		FROM v JOIN tenant_users tu ON tu.id = v.id
		CROSS JOIN LATERAL (
			SELECT COALESCE(GREATEST(tu.linked_at, (SELECT MAX(h.effective_to) FROM tree_history h WHERE h.tenant_user_id = tu.id)), tu.created_at) AS since
		) s
		WHERE s.since < v.until
	`

	queryTreeCloseMoved = `WITH v AS (SELECT * FROM unnest($1::uuid[], $2::timestamptz[]) x(id, until))` + treeHistoryInsert

	queryTreeMove = `
		UPDATE tenant_users tu
		SET role = v.role, parent_tenant_user_id = v.parent_id, updated_at = NOW(),
		    tree_path = CASE WHEN p.id IS NULL THEN '' ELSE COALESCE(NULLIF(p.tree_path, ''), p.id::text) || '` + entity.TreePathSeparator + `' END || tu.id::text,
		    linked_at = CASE WHEN v.role = '` + entity.RoleF2 + `' AND v.parent_id IS NULL THEN NULL ELSE v.at END
		FROM unnest($1::uuid[], $2::timestamptz[], $3::text[], $4::uuid[]) v(id, at, role, parent_id)
		LEFT JOIN tenant_users p ON p.id = v.parent_id
		WHERE tu.id = v.id
	`

	// queryTreeRefreshPaths follows a move of an upline: only F2s stand below him by then.
	queryTreeRefreshPaths = `
		UPDATE tenant_users tu SET tree_path = p.tree_path || '` + entity.TreePathSeparator + `' || tu.id::text, updated_at = NOW()
		FROM tenant_users p
		WHERE p.id = ANY($1) AND tu.parent_tenant_user_id = p.id AND tu.role = '` + entity.RoleF2 + `'
	`

	// queryTreeEndBranches leaves everyone who was below a member of $2 at or after his time in $3 without an upline from then
	// on. The broker dates changes back, so the past below him may be recorded already.
	queryTreeEndBranches = `
		WITH cut AS (
			SELECT h.id, v.at FROM unnest($2::uuid[], $3::timestamptz[]) v(upline, at)
			JOIN tree_history h ON h.tenant_id = $1 AND h.parent_tenant_user_id = v.upline AND h.effective_to > v.at
		), later AS (
			INSERT INTO tree_history (tenant_id, tenant_user_id, role, parent_tenant_user_id, effective_from, effective_to, reason, changed_by)
			SELECT h.tenant_id, h.tenant_user_id, h.role, NULL, cut.at, h.effective_to, h.reason, h.changed_by
			FROM cut JOIN tree_history h USING (id) WHERE h.effective_from < cut.at
		)
		UPDATE tree_history h
		SET parent_tenant_user_id = CASE WHEN h.effective_from < cut.at THEN h.parent_tenant_user_id END,
		    effective_to = CASE WHEN h.effective_from < cut.at THEN cut.at ELSE h.effective_to END
		FROM cut WHERE h.id = cut.id
	`

	queryTreeSetStatus = `
		UPDATE tenant_users
		SET status = $2, status_reason = $3, status_changed_at = $4, status_changed_by = $5, updated_at = $4
		WHERE id = $1
	`
)

// queryTreePositionAt selects role, parent_id and since of one member at one time.
// One statement, so a move that commits meanwhile is seen in both halves or in neither.
// A row covers a trade from the whole second it started in, like the linked_at rule; where two rows meet, the older one wins.
const queryTreePositionAt = `
		SELECT COALESCE(h.role, tu.role) AS role,
		       CASE WHEN h.id IS NULL THEN tu.parent_tenant_user_id ELSE h.parent_tenant_user_id END AS parent_id,
		       CASE WHEN h.id IS NULL THEN tu.linked_at ELSE h.effective_from END AS since
		FROM tenant_users tu
		LEFT JOIN LATERAL (
			SELECT id, role, parent_tenant_user_id, effective_from FROM tree_history
			WHERE tenant_user_id = tu.id AND effective_to > $2 AND date_trunc('second', effective_from) <= $2
			ORDER BY effective_to
			LIMIT 1
		) h ON TRUE
		WHERE tu.id = $1
`

// queryTreePlaceAt is the position a trade closed at $2 is split in: the one its trader had then or, when he had none, his next
// one. since is when that position began. Only an F0 has a place without an upline.
const queryTreePlaceAt = `
	SELECT role, parent_id, since FROM (
		SELECT role, parent_tenant_user_id AS parent_id, effective_from AS since, effective_to AS until
		FROM tree_history WHERE tenant_user_id = $1 AND effective_to > $2
		UNION ALL
		SELECT role, parent_tenant_user_id, COALESCE(linked_at, created_at), 'infinity' FROM tenant_users WHERE id = $1
	) p
	WHERE role = '` + entity.RoleF0 + `' OR parent_id IS NOT NULL
	ORDER BY until LIMIT 1
`

// TreeHistoryRepository reads the tree as it was and rewrites it; every write needs LockTree first.
type TreeHistoryRepository interface {
	// LockTree serializes every change of one tenant's tree and rates until the transaction ends. Take it before
	// reading the tree and before choosing the time a change takes effect.
	LockTree(ctx context.Context, tenantID uuid.UUID) error
	// PositionAt is where the member stood in the tree at the given time.
	PositionAt(ctx context.Context, tenantUserID uuid.UUID, at time.Time) (*entity.TreePosition, error)
	// PlaceAt is the position a trade the member closed at the given time belongs to: the one he had then, or else the first one
	// he got after it. It is nil when he never had one since.
	PlaceAt(ctx context.Context, tenantUserID uuid.UUID, at time.Time) (*entity.TreePosition, error)
	// LockTreeShared keeps the tree and its rates as they are until the transaction ends; readers do not block each other.
	LockTreeShared(ctx context.Context, tenantID uuid.UUID) error
	// MoveMembers ends each member's current position at the time of his move and starts the new one. One call cannot
	// depend on another of its own moves: parents first.
	MoveMembers(ctx context.Context, moves []entity.TreeMove) error
	// RefreshPaths rewrites the path of the F2s below uplines who moved.
	RefreshPaths(ctx context.Context, uplines []uuid.UUID) error
	// EndBranches leaves everyone who was below an upline after the time he stopped being one without an upline for that time.
	EndBranches(ctx context.Context, tenantID uuid.UUID, uplines []uuid.UUID, at []time.Time) error
	SetStatus(ctx context.Context, id uuid.UUID, status, reason string, adminID uuid.UUID, at time.Time) error
}

func (r *tenantUserRepository) LockTree(ctx context.Context, tenantID uuid.UUID) error {
	return r.exec(ctx, queryTreeLock, tenantID)
}

func (r *tenantUserRepository) PositionAt(ctx context.Context, tenantUserID uuid.UUID, at time.Time) (*entity.TreePosition, error) {
	var p entity.TreePosition
	err := database.ResolveExecutor(ctx, r.db, nil).QueryRow(ctx, queryTreePositionAt, tenantUserID, at).
		Scan(&p.Role, &p.ParentTenantUserID, &p.LinkedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTenantUserNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (r *tenantUserRepository) PlaceAt(ctx context.Context, tenantUserID uuid.UUID, at time.Time) (*entity.TreePosition, error) {
	var p entity.TreePosition
	err := database.ResolveExecutor(ctx, r.db, nil).QueryRow(ctx, queryTreePlaceAt, tenantUserID, at).
		Scan(&p.Role, &p.ParentTenantUserID, &p.LinkedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &p, err
}

func (r *tenantUserRepository) LockTreeShared(ctx context.Context, tenantID uuid.UUID) error {
	return r.exec(ctx, queryTreeLockShared, tenantID)
}

func (r *tenantUserRepository) MoveMembers(ctx context.Context, moves []entity.TreeMove) error {
	if len(moves) == 0 {
		return nil
	}
	n := len(moves)
	ids, at, roles, parents := make([]uuid.UUID, n), make([]time.Time, n), make([]string, n), make([]*uuid.UUID, n)
	for i, m := range moves {
		ids[i], at[i], roles[i], parents[i] = m.MemberID, m.At, m.Role, m.ParentID
	}
	if err := r.exec(ctx, queryTreeCloseMoved, ids, at); err != nil {
		return err
	}
	return r.exec(ctx, queryTreeMove, ids, at, roles, parents)
}

func (r *tenantUserRepository) RefreshPaths(ctx context.Context, uplines []uuid.UUID) error {
	return r.exec(ctx, queryTreeRefreshPaths, uplines)
}

func (r *tenantUserRepository) EndBranches(ctx context.Context, tenantID uuid.UUID, uplines []uuid.UUID, at []time.Time) error {
	return r.exec(ctx, queryTreeEndBranches, tenantID, uplines, at)
}

func (r *tenantUserRepository) SetStatus(ctx context.Context, id uuid.UUID, status, reason string, adminID uuid.UUID, at time.Time) error {
	return r.exec(ctx, queryTreeSetStatus, id, status, reason, at, adminID)
}

func (r *tenantUserRepository) exec(ctx context.Context, query string, args ...any) error {
	_, err := database.ResolveExecutor(ctx, r.db, nil).Exec(ctx, query, args...)
	return err
}
