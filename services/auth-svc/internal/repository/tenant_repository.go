package repository

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
)

const (
	queryTenantFindByCode = `
		SELECT id, code, name, status, sso_issuer, sso_client_id, sso_client_secret_enc, created_at, updated_at
		FROM tenants
		WHERE LOWER(code) = LOWER($1)
		LIMIT 1
	`
	queryTenantFindByID = `
		SELECT id, code, name, status, sso_issuer, sso_client_id, sso_client_secret_enc, created_at, updated_at
		FROM tenants
		WHERE id = $1
		LIMIT 1
	`
)

// TenantRepository defines persistence operations for Tenant.
type TenantRepository interface {
	FindByCode(ctx context.Context, code string) (*entity.Tenant, error)
	FindByID(ctx context.Context, id uuid.UUID) (*entity.Tenant, error)
}

type tenantRepository struct {
	db database.DBTX
}

// NewTenantRepository creates a pgx-backed TenantRepository.
func NewTenantRepository(db database.DBTX) TenantRepository {
	return &tenantRepository{db: db}
}

func (r *tenantRepository) FindByCode(ctx context.Context, code string) (*entity.Tenant, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	row := executor.QueryRow(ctx, queryTenantFindByCode, strings.TrimSpace(code))
	tenant, err := scanTenant(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantNotFound
		}
		return nil, err
	}
	return tenant, nil
}

func (r *tenantRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.Tenant, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	row := executor.QueryRow(ctx, queryTenantFindByID, id)
	tenant, err := scanTenant(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantNotFound
		}
		return nil, err
	}
	return tenant, nil
}
