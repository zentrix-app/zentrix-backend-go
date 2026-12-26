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

const (
	queryTreeLock = `SELECT pg_advisory_xact_lock(hashtext('wallet.tree'), hashtext($1::uuid::text))`

	// One statement, so a move that commits meanwhile is seen in both halves or in neither.
	// A row covers a trade from the whole second it started in, like the linked_at rule; where two rows meet, the older one wins.
	queryTreePositionAt = `
		SELECT COALESCE(h.role, tu.role),
		       CASE WHEN h.id IS NULL THEN tu.parent_tenant_user_id ELSE h.parent_tenant_user_id END,
		       CASE WHEN h.id IS NULL THEN tu.linked_at ELSE h.effective_from END
		FROM tenant_users tu
		LEFT JOIN LATERAL (
			SELECT id, role, parent_tenant_user_id, effective_from FROM tree_history
			WHERE tenant_user_id = tu.id AND effective_to > $2 AND date_trunc('second', effective_from) <= $2
			ORDER BY effective_to
			LIMIT 1
		) h ON TRUE
		WHERE tu.id = $1
	`

	// Terms of F0s follow each other without a gap, so the first one that ended after the trade held it;
	// this also covers a trade closed before the first F0 signed in.
	queryTreeF0At = `
		SELECT COALESCE(
			(SELECT tenant_user_id FROM tree_history WHERE tenant_id = $1 AND role = '` + entity.RoleF0 + `' AND effective_to > $2 ORDER BY effective_to LIMIT 1),
			(SELECT id FROM tenant_users WHERE tenant_id = $1 AND role = '` + entity.RoleF0 + `')
		)
	`

	// A later change starts where the member's previous row ended.
	queryTreeRecordHistory = `
		INSERT INTO tree_history (tenant_id, tenant_user_id, role, parent_tenant_user_id, effective_from, effective_to, reason, changed_by)
		SELECT tu.tenant_id, tu.id, tu.role, tu.parent_tenant_user_id, s.since, $2, $3, $4
		FROM tenant_users tu
		CROSS JOIN LATERAL (
			SELECT GREATEST(COALESCE(tu.linked_at, tu.created_at),
			                (SELECT MAX(h.effective_to) FROM tree_history h WHERE h.tenant_user_id = tu.id)) AS since
		) s
		WHERE tu.id = ANY($1) AND s.since < $2
	`

	queryTreeMoveChildren = `
		UPDATE tenant_users
		SET parent_tenant_user_id = $2::uuid, tree_path = $3 || '` + entity.TreePathSeparator + `' || id::text, linked_at = $4, updated_at = $4
		WHERE id = ANY($1)
	`

	queryTreeDemoteF0 = `
		UPDATE tenant_users
		SET role = '` + entity.RoleF2 + `', referral_code = NULL, tree_path = id::text, updated_at = $2
		WHERE id = $1 AND role = '` + entity.RoleF0 + `'
	`

	queryTreeAdoptBranches = `
		UPDATE tenant_users tu
		SET parent_tenant_user_id = CASE WHEN tu.parent_tenant_user_id = $2::uuid THEN $3::uuid ELSE tu.parent_tenant_user_id END,
		    tree_path = $3::uuid::text || '` + entity.TreePathSeparator + `'
		                || CASE WHEN tu.parent_tenant_user_id = $2::uuid THEN '' ELSE tu.parent_tenant_user_id::text || '` + entity.TreePathSeparator + `' END
		                || tu.id::text,
		    updated_at = $4
		WHERE tu.tenant_id = $1
		  AND (tu.parent_tenant_user_id = $2::uuid
		       OR tu.parent_tenant_user_id IN (SELECT id FROM tenant_users WHERE parent_tenant_user_id = $2::uuid))
	`

	queryTreeSetStatus = `
		UPDATE tenant_users
		SET status = $2, status_reason = $3, status_changed_at = $4, status_changed_by = $5, updated_at = $4
		WHERE id = $1
	`
)

// TreeHistoryRepository reads the tree as it was and rewrites it; every write needs LockTree first.
type TreeHistoryRepository interface {
	// LockTree serializes every change of one tenant's tree and rates until the transaction ends. Take it before
	// reading the tree and before choosing the time a change takes effect.
	LockTree(ctx context.Context, tenantID uuid.UUID) error
	// PositionAt is where the member stood in the tree at the given time.
	PositionAt(ctx context.Context, tenantUserID uuid.UUID, at time.Time) (*entity.TreePosition, error)
	// F0At is the tenant's F0 at the given time.
	F0At(ctx context.Context, tenantID uuid.UUID, at time.Time) (uuid.UUID, error)
	// RecordHistory saves the members' current positions as ending at the given time; call it before changing them.
	RecordHistory(ctx context.Context, ids []uuid.UUID, until time.Time, reason string, adminID uuid.UUID) error
	// MoveChildren puts members under another F1 from the given time on.
	MoveChildren(ctx context.Context, ids []uuid.UUID, to *entity.TenantUser, at time.Time) error
	// DemoteF0 makes the F0 an unlinked F2 without a code; the caller appoints the next F0 in the same transaction.
	DemoteF0(ctx context.Context, f0ID uuid.UUID, at time.Time) error
	// AdoptBranches puts the F1s of one F0 under another and rewrites the path of everyone below.
	AdoptBranches(ctx context.Context, tenantID, fromF0, toF0 uuid.UUID, at time.Time) error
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

func (r *tenantUserRepository) F0At(ctx context.Context, tenantID uuid.UUID, at time.Time) (uuid.UUID, error) {
	var id *uuid.UUID
	if err := database.ResolveExecutor(ctx, r.db, nil).QueryRow(ctx, queryTreeF0At, tenantID, at).Scan(&id); err != nil {
		return uuid.Nil, err
	}
	if id == nil {
		return uuid.Nil, ErrTenantUserNotFound
	}
	return *id, nil
}

func (r *tenantUserRepository) RecordHistory(ctx context.Context, ids []uuid.UUID, until time.Time, reason string, adminID uuid.UUID) error {
	return r.exec(ctx, queryTreeRecordHistory, ids, until, reason, adminID)
}

func (r *tenantUserRepository) MoveChildren(ctx context.Context, ids []uuid.UUID, to *entity.TenantUser, at time.Time) error {
	return r.exec(ctx, queryTreeMoveChildren, ids, to.ID, to.TreePath, at)
}

func (r *tenantUserRepository) DemoteF0(ctx context.Context, f0ID uuid.UUID, at time.Time) error {
	return r.exec(ctx, queryTreeDemoteF0, f0ID, at)
}

func (r *tenantUserRepository) AdoptBranches(ctx context.Context, tenantID, fromF0, toF0 uuid.UUID, at time.Time) error {
	return r.exec(ctx, queryTreeAdoptBranches, tenantID, fromF0, toF0, at)
}

func (r *tenantUserRepository) SetStatus(ctx context.Context, id uuid.UUID, status, reason string, adminID uuid.UUID, at time.Time) error {
	return r.exec(ctx, queryTreeSetStatus, id, status, reason, at, adminID)
}

func (r *tenantUserRepository) exec(ctx context.Context, query string, args ...any) error {
	_, err := database.ResolveExecutor(ctx, r.db, nil).Exec(ctx, query, args...)
	return err
}
