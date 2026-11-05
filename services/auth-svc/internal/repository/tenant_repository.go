package repository

import (
	"context"
	"errors"
	"strings"
	"time"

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
	queryTenantCreate = `
		INSERT INTO tenants (id, code, name, status, sso_issuer, sso_client_id, sso_client_secret_enc, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING created_at, updated_at
	`
	queryTenantUpdate = `
		UPDATE tenants
		SET code = $1, name = $2, status = $3, sso_issuer = $4, sso_client_id = $5, sso_client_secret_enc = $6, updated_at = $7
		WHERE id = $8
	`
)

// TenantRepository defines persistence operations for Tenant.
type TenantRepository interface {
	FindByCode(ctx context.Context, code string) (*entity.Tenant, error)
	FindByID(ctx context.Context, id uuid.UUID) (*entity.Tenant, error)
	Create(ctx context.Context, tenant *entity.Tenant) error
	Update(ctx context.Context, tenant *entity.Tenant) error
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

func (r *tenantRepository) Create(ctx context.Context, tenant *entity.Tenant) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if tenant.ID == uuid.Nil {
		tenant.ID = uuid.New()
	}
	now := time.Now().UTC()
	if tenant.CreatedAt.IsZero() {
		tenant.CreatedAt = now
	}
	tenant.UpdatedAt = now
	err := executor.QueryRow(ctx, queryTenantCreate,
		tenant.ID,
		tenant.Code,
		tenant.Name,
		tenant.Status,
		tenant.SsoIssuer,
		tenant.SsoClientID,
		tenant.SsoClientSecretEnc,
		tenant.CreatedAt,
		tenant.UpdatedAt,
	).Scan(&tenant.CreatedAt, &tenant.UpdatedAt)
	if err != nil {
		if IsUniqueViolation(err) {
			return ErrDuplicate
		}
		return err
	}
	return nil
}

func (r *tenantRepository) Update(ctx context.Context, tenant *entity.Tenant) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	tenant.UpdatedAt = time.Now().UTC()
	cmd, err := executor.Exec(ctx, queryTenantUpdate,
		tenant.Code,
		tenant.Name,
		tenant.Status,
		tenant.SsoIssuer,
		tenant.SsoClientID,
		tenant.SsoClientSecretEnc,
		tenant.UpdatedAt,
		tenant.ID,
	)
	if err != nil {
		if IsUniqueViolation(err) {
			return ErrDuplicate
		}
		return err
	}
	if cmd.RowsAffected() == 0 {
		return ErrTenantNotFound
	}
	return nil
}
