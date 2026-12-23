package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
)

const (
	queryTenantUserFindByID = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, tree_path, status, created_at, updated_at
		FROM tenant_users
		WHERE id = $1
	`
	queryTenantUserFindByExternalUUID = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, tree_path, status, created_at, updated_at
		FROM tenant_users
		WHERE tenant_id = $1 AND external_user_uuid = $2
	`
	queryTenantUserFindProfileByID = `
		SELECT 
			tu.id, tu.tenant_id, tu.user_id, tu.external_user_uuid, tu.role,
			COALESCE(tu.display_name, ''),
			tu.referral_code, tu.parent_tenant_user_id, tu.linked_at,
			p.referral_code AS parent_referral_code
		FROM tenant_users tu
		LEFT JOIN tenant_users p ON tu.parent_tenant_user_id = p.id
		WHERE tu.id = $1
	`
	queryTenantUserCreate = `
		INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role, tree_path, status, created_at, updated_at, display_name)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NULLIF($10, ''))
		RETURNING created_at, updated_at
	`
	queryTenantUserSetDisplayName = `
		UPDATE tenant_users SET display_name = $2, updated_at = NOW()
		WHERE id = $1 AND display_name IS DISTINCT FROM $2
	`
)

// TenantUserRepository defines persistence operations for TenantUser memberships.
type TenantUserRepository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error)
	FindByExternalUUID(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error)
	FindProfileByID(ctx context.Context, id uuid.UUID) (*entity.TenantUserProfile, error)
	// SetDisplayName stores the name this tenant's provider gave the member.
	SetDisplayName(ctx context.Context, id uuid.UUID, name string) error
	// CreateMembership inserts the user (when user.ID == 0) and the membership in one transaction, or returns
	// ErrTenantChanged when tenant no longer has the SSO settings the identity was verified with.
	CreateMembership(ctx context.Context, tenant *entity.Tenant, user *entity.User, membership *entity.TenantUser) error
}

type tenantUserRepository struct {
	pool *pgxpool.Pool
}

// NewTenantUserRepository creates a pgx-backed TenantUserRepository.
func NewTenantUserRepository(pool *pgxpool.Pool) TenantUserRepository {
	return &tenantUserRepository{pool: pool}
}

func (r *tenantUserRepository) find(ctx context.Context, query string, args ...any) (*entity.TenantUser, error) {
	tu, err := scanTenantUser(database.ResolveExecutor(ctx, r.pool, nil).QueryRow(ctx, query, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTenantUserNotFound
	}
	return tu, err
}

func (r *tenantUserRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error) {
	return r.find(ctx, queryTenantUserFindByID, id)
}

func (r *tenantUserRepository) FindByExternalUUID(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error) {
	return r.find(ctx, queryTenantUserFindByExternalUUID, tenantID, externalUUID)
}

func (r *tenantUserRepository) FindProfileByID(ctx context.Context, id uuid.UUID) (*entity.TenantUserProfile, error) {
	row := database.ResolveExecutor(ctx, r.pool, nil).QueryRow(ctx, queryTenantUserFindProfileByID, id)
	var p entity.TenantUserProfile
	if err := row.Scan(
		&p.ID,
		&p.TenantID,
		&p.UserID,
		&p.ExternalUserUUID,
		&p.Role,
		&p.DisplayName,
		&p.ReferralCode,
		&p.ParentTenantUserID,
		&p.LinkedAt,
		&p.ParentReferralCode,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantUserNotFound
		}
		return nil, err
	}
	return &p, nil
}

func (r *tenantUserRepository) SetDisplayName(ctx context.Context, id uuid.UUID, name string) error {
	_, err := database.ResolveExecutor(ctx, r.pool, nil).Exec(ctx, queryTenantUserSetDisplayName, id, name)
	return err
}

func (r *tenantUserRepository) CreateMembership(ctx context.Context, tenant *entity.Tenant, user *entity.User, membership *entity.TenantUser) error {
	err := database.WithinTransaction(ctx, r.pool, func(txCtx context.Context) error {
		tx := database.ResolveExecutor(txCtx, r.pool, nil)
		if err := confirmTenant(txCtx, tx, tenant); err != nil {
			return err
		}
		if user.ID == 0 {
			now := time.Now().UTC()
			if user.CreatedAt.IsZero() {
				user.CreatedAt = now
			}
			user.UpdatedAt = now
			if err := tx.QueryRow(txCtx, queryUserCreate,
				user.Name,
				user.Email,
				user.EmailVerified,
				user.Status,
				user.LastLoginAt,
				user.CreatedAt,
				user.UpdatedAt,
			).Scan(&user.ID, &user.CreatedAt, &user.UpdatedAt); err != nil {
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
		return tx.QueryRow(txCtx, queryTenantUserCreate,
			membership.ID,
			membership.TenantID,
			membership.UserID,
			membership.ExternalUserUUID,
			membership.Role,
			membership.TreePath,
			membership.Status,
			membership.CreatedAt,
			membership.UpdatedAt,
			membership.DisplayName,
		).Scan(&membership.CreatedAt, &membership.UpdatedAt)
	})
	if database.IsUniqueViolation(err) {
		return ErrDuplicate
	}
	return err
}
