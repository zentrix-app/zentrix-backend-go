package repository

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
)

const (
	queryTenantUserFindMembershipByClient = `
		SELECT id
		FROM tenant_users
		WHERE tenant_id = $1 AND external_user_uuid = $2
		LIMIT 1
	`
)

// TenantUserRepository queries user memberships within a tenant.
type TenantUserRepository interface {
	// FindMembershipByClient returns the internal tenant_user_id for an external client ID,
	// or (nil, nil) if not yet registered/linked.
	FindMembershipByClient(ctx context.Context, tenantID uuid.UUID, clientID string) (*uuid.UUID, error)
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
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &id, nil
}
