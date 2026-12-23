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
		SELECT ` + queryTenantColumns + `
		FROM tenants
		WHERE LOWER(code) = LOWER($1)
		LIMIT 1
	`
	queryTenantFindByID = `
		SELECT ` + queryTenantColumns + `
		FROM tenants
		WHERE id = $1
		LIMIT 1
	`
	// FOR SHARE waits for a running settings change and re-checks the row afterwards.
	queryTenantConfirm = `
		SELECT TRUE FROM tenants
		WHERE id = $1 AND status = 'ACTIVE' AND sso_issuer = $2 AND sso_client_id = $3
		  AND sessions_revoked_at IS NOT DISTINCT FROM $4
		FOR SHARE
	`
	queryTenantActiveSSOCodes = `
		SELECT LOWER(code) FROM tenants
		WHERE status = 'ACTIVE' AND sso_issuer <> '' AND sso_client_id <> ''
		ORDER BY 1
	`
)

// TenantRepository defines persistence operations for Tenant.
type TenantRepository interface {
	FindByCode(ctx context.Context, code string) (*entity.Tenant, error)
	FindByID(ctx context.Context, id uuid.UUID) (*entity.Tenant, error)
	// ConfirmUnchanged returns ErrTenantChanged unless t is still ACTIVE with the SSO settings it was read with.
	ConfirmUnchanged(ctx context.Context, t *entity.Tenant) error
	// ActiveSSOCodes lists the lowercase codes of tenants whose members can log in.
	ActiveSSOCodes(ctx context.Context) ([]string, error)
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

func confirmTenant(ctx context.Context, db database.DBTX, t *entity.Tenant) error {
	var ok bool
	err := db.QueryRow(ctx, queryTenantConfirm, t.ID, t.SsoIssuer, t.SsoClientID, t.SessionsRevokedAt).Scan(&ok)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrTenantChanged
	}
	return err
}

func (r *tenantRepository) ConfirmUnchanged(ctx context.Context, t *entity.Tenant) error {
	return confirmTenant(ctx, database.ResolveExecutor(ctx, r.db, nil), t)
}

func activeSSOCodes(ctx context.Context, db database.DBTX) ([]string, error) {
	rows, err := db.Query(ctx, queryTenantActiveSSOCodes)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (r *tenantRepository) ActiveSSOCodes(ctx context.Context) ([]string, error) {
	return activeSSOCodes(ctx, database.ResolveExecutor(ctx, r.db, nil))
}
