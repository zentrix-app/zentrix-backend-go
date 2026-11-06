package repository

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
)

// SQL query constants for tenant users.
const (
	queryTenantUserFindMembershipByClient = `
		SELECT id
		FROM tenant_users
		WHERE tenant_id = $1 AND external_user_uuid = $2
		LIMIT 1
	`

	queryTenantUserFindByID = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, referral_code,
		       parent_tenant_user_id, tree_path, linked_at, status, created_at, updated_at
		FROM tenant_users
		WHERE id = $1
		LIMIT 1
	`
)

// TenantUserRepository queries user memberships within a tenant.
type TenantUserRepository interface {
	// FindMembershipByClient returns the internal tenant_user_id for an external client ID,
	// or (nil, nil) if not yet registered/linked.
	FindMembershipByClient(ctx context.Context, tenantID uuid.UUID, clientID string) (*uuid.UUID, error)
	// FindByID returns the tenant user or ErrTenantUserNotFound.
	FindByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error)
}

type tenantUserRepository struct {
	db database.DBTX
}

// NewTenantUserRepository creates a new TenantUserRepository instance.
func NewTenantUserRepository(db database.DBTX) TenantUserRepository {
	return &tenantUserRepository{db: db}
}

func (r *tenantUserRepository) FindMembershipByClient(ctx context.Context, tenantID uuid.UUID, clientID string) (*uuid.UUID, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var id uuid.UUID
	err := executor.QueryRow(ctx, queryTenantUserFindMembershipByClient, tenantID, clientID).Scan(&id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, ErrTenantUserNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &id, nil
}

func (r *tenantUserRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	return scanTenantUser(executor.QueryRow(ctx, queryTenantUserFindByID, id))
}
