package repository

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
)

var (
	ErrTenantNotFound     = errors.New("tenant not found")
	ErrTenantUserNotFound = errors.New("tenant user not found")
	// ErrDuplicate is returned when a concurrent first login created the same row.
	ErrDuplicate = errors.New("duplicate record")
)

// SSORepository holds the lookups needed to turn a verified broker identity into a user.
type SSORepository interface {
	FindTenantByCode(ctx context.Context, code string) (*entity.Tenant, error)
	FindTenantByID(ctx context.Context, id uuid.UUID) (*entity.Tenant, error)
	FindTenantUserByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error)
	FindTenantUserByExternalUUID(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error)
	// FindUserByEmailAnyStatus ignores status so a LOCKED user is reported as locked, not missing.
	FindUserByEmailAnyStatus(ctx context.Context, email string) (*entity.User, error)
	FindUserByIDAnyStatus(ctx context.Context, id uint64) (*entity.User, error)
	// CreateMembership inserts the user (when user.ID == 0) and the tenant membership in one transaction.
	CreateMembership(ctx context.Context, user *entity.User, membership *entity.TenantUser) error
}

type ssoRepository struct {
	pool *pgxpool.Pool
}

func NewSSORepository(pool *pgxpool.Pool) SSORepository {
	return &ssoRepository{pool: pool}
}

func (r *ssoRepository) FindTenantByCode(ctx context.Context, code string) (*entity.Tenant, error) {
	executor := database.ResolveExecutor(ctx, r.pool, nil)
	const query = `
		SELECT id, code, name, status, sso_issuer, sso_client_id, sso_client_secret_enc, created_at, updated_at
		FROM tenants
		WHERE LOWER(code) = LOWER($1)
		LIMIT 1
	`
	var tenant entity.Tenant
	err := executor.QueryRow(ctx, query, strings.TrimSpace(code)).Scan(
		&tenant.ID,
		&tenant.Code,
		&tenant.Name,
		&tenant.Status,
		&tenant.SsoIssuer,
		&tenant.SsoClientID,
		&tenant.SsoClientSecretEnc,
		&tenant.CreatedAt,
		&tenant.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantNotFound
		}
		return nil, err
	}
	return &tenant, nil
}

func (r *ssoRepository) FindTenantByID(ctx context.Context, id uuid.UUID) (*entity.Tenant, error) {
	executor := database.ResolveExecutor(ctx, r.pool, nil)
	const query = `
		SELECT id, code, name, status, sso_issuer, sso_client_id, sso_client_secret_enc, created_at, updated_at
		FROM tenants
		WHERE id = $1
		LIMIT 1
	`
	var tenant entity.Tenant
	err := executor.QueryRow(ctx, query, id).Scan(
		&tenant.ID,
		&tenant.Code,
		&tenant.Name,
		&tenant.Status,
		&tenant.SsoIssuer,
		&tenant.SsoClientID,
		&tenant.SsoClientSecretEnc,
		&tenant.CreatedAt,
		&tenant.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantNotFound
		}
		return nil, err
	}
	return &tenant, nil
}

func (r *ssoRepository) FindTenantUserByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.pool, nil)
	const query = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, tree_path, status, created_at, updated_at
		FROM tenant_users
		WHERE id = $1
		LIMIT 1
	`
	var tu entity.TenantUser
	err := executor.QueryRow(ctx, query, id).Scan(
		&tu.ID,
		&tu.TenantID,
		&tu.UserID,
		&tu.ExternalUserUUID,
		&tu.Role,
		&tu.TreePath,
		&tu.Status,
		&tu.CreatedAt,
		&tu.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantUserNotFound
		}
		return nil, err
	}
	return &tu, nil
}

func (r *ssoRepository) FindTenantUserByExternalUUID(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.pool, nil)
	const query = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, tree_path, status, created_at, updated_at
		FROM tenant_users
		WHERE tenant_id = $1 AND external_user_uuid = $2
		LIMIT 1
	`
	var tu entity.TenantUser
	err := executor.QueryRow(ctx, query, tenantID, externalUUID).Scan(
		&tu.ID,
		&tu.TenantID,
		&tu.UserID,
		&tu.ExternalUserUUID,
		&tu.Role,
		&tu.TreePath,
		&tu.Status,
		&tu.CreatedAt,
		&tu.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantUserNotFound
		}
		return nil, err
	}
	return &tu, nil
}

func (r *ssoRepository) FindUserByEmailAnyStatus(ctx context.Context, email string) (*entity.User, error) {
	executor := database.ResolveExecutor(ctx, r.pool, nil)
	const query = `
		SELECT id, name, email, email_verified, status, last_login_at, created_at, updated_at
		FROM users
		WHERE LOWER(email) = LOWER($1)
		LIMIT 1
	`
	var user entity.User
	err := executor.QueryRow(ctx, query, strings.TrimSpace(email)).Scan(
		&user.ID,
		&user.Name,
		&user.Email,
		&user.EmailVerified,
		&user.Status,
		&user.LastLoginAt,
		&user.CreatedAt,
		&user.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

func (r *ssoRepository) FindUserByIDAnyStatus(ctx context.Context, id uint64) (*entity.User, error) {
	executor := database.ResolveExecutor(ctx, r.pool, nil)
	const query = `
		SELECT id, name, email, email_verified, status, last_login_at, created_at, updated_at
		FROM users
		WHERE id = $1
		LIMIT 1
	`
	var user entity.User
	err := executor.QueryRow(ctx, query, id).Scan(
		&user.ID,
		&user.Name,
		&user.Email,
		&user.EmailVerified,
		&user.Status,
		&user.LastLoginAt,
		&user.CreatedAt,
		&user.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

func (r *ssoRepository) CreateMembership(ctx context.Context, user *entity.User, membership *entity.TenantUser) error {
	err := database.WithinTransaction(ctx, r.pool, func(txCtx context.Context) error {
		txExecutor := database.ResolveExecutor(txCtx, r.pool, nil)
		if user.ID == 0 {
			now := time.Now().UTC()
			if user.CreatedAt.IsZero() {
				user.CreatedAt = now
			}
			user.UpdatedAt = now
			const userQuery = `
				INSERT INTO users (name, email, email_verified, status, last_login_at, created_at, updated_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7)
				RETURNING id, created_at, updated_at
			`
			err := txExecutor.QueryRow(txCtx, userQuery,
				user.Name,
				user.Email,
				user.EmailVerified,
				user.Status,
				user.LastLoginAt,
				user.CreatedAt,
				user.UpdatedAt,
			).Scan(&user.ID, &user.CreatedAt, &user.UpdatedAt)
			if err != nil {
				return err
			}
		}

		membership.UserID = user.ID
		if membership.ID == uuid.Nil {
			membership.ID = uuid.New()
		}
		now := time.Now().UTC()
		if membership.CreatedAt.IsZero() {
			membership.CreatedAt = now
		}
		membership.UpdatedAt = now

		const tuQuery = `
			INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role, tree_path, status, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			RETURNING created_at, updated_at
		`
		return txExecutor.QueryRow(txCtx, tuQuery,
			membership.ID,
			membership.TenantID,
			membership.UserID,
			membership.ExternalUserUUID,
			membership.Role,
			membership.TreePath,
			membership.Status,
			membership.CreatedAt,
			membership.UpdatedAt,
		).Scan(&membership.CreatedAt, &membership.UpdatedAt)
	})
	if isUniqueViolation(err) {
		return ErrDuplicate
	}
	return err
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
