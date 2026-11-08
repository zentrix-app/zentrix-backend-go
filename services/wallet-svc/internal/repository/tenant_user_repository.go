package repository

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

const (
	queryTenantUserFindByID = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, referral_code,
		       parent_tenant_user_id, tree_path, linked_at, status, created_at, updated_at
		FROM tenant_users
		WHERE id = $1
		LIMIT 1
	`

	queryTenantUserFindByExternalUUID = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, referral_code,
		       parent_tenant_user_id, tree_path, linked_at, status, created_at, updated_at
		FROM tenant_users
		WHERE tenant_id = $1 AND external_user_uuid = $2
		LIMIT 1
	`

	queryTenantUserFindByReferralCode = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, referral_code,
		       parent_tenant_user_id, tree_path, linked_at, status, created_at, updated_at
		FROM tenant_users
		WHERE tenant_id = $1 AND UPPER(referral_code) = UPPER($2)
		LIMIT 1
	`

	queryTenantUserCreate = `
		INSERT INTO tenant_users (
			id, tenant_id, user_id, external_user_uuid, role, referral_code,
			parent_tenant_user_id, tree_path, linked_at, status, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING created_at, updated_at
	`

	queryTenantUserUpdate = `
		UPDATE tenant_users
		SET tenant_id = $1, user_id = $2, external_user_uuid = $3, role = $4, referral_code = $5,
		    parent_tenant_user_id = $6, tree_path = $7, linked_at = $8, status = $9, updated_at = $10
		WHERE id = $11
	`

	queryTenantUserFindByUserID = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, referral_code,
		       parent_tenant_user_id, tree_path, linked_at, status, created_at, updated_at
		FROM tenant_users
		WHERE tenant_id = $1 AND user_id = $2
		LIMIT 1
	`

	queryTenantUserFindF0ByTenant = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, referral_code,
		       parent_tenant_user_id, tree_path, linked_at, status, created_at, updated_at
		FROM tenant_users
		WHERE tenant_id = $1 AND role = '` + entity.RoleF0 + `'
		LIMIT 1
	`

	queryTenantUserFindChildren = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, referral_code,
		       parent_tenant_user_id, tree_path, linked_at, status, created_at, updated_at
		FROM tenant_users
		WHERE parent_tenant_user_id = $1
		ORDER BY created_at ASC
	`

	queryTenantUserFindChildrenByParentIDs = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, referral_code,
		       parent_tenant_user_id, tree_path, linked_at, status, created_at, updated_at
		FROM tenant_users
		WHERE parent_tenant_user_id = ANY($1)
		ORDER BY created_at ASC
	`

	queryUserFindByID = `
		SELECT id, name, email, email_verified, status
		FROM users
		WHERE id = $1
		LIMIT 1
	`
)

type TenantUserRepository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error)
	FindByExternalUUID(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error)
	FindByReferralCode(ctx context.Context, tenantID uuid.UUID, referralCode string) (*entity.TenantUser, error)
	Create(ctx context.Context, user *entity.TenantUser) error
	Update(ctx context.Context, user *entity.TenantUser) error
	FindByUserID(ctx context.Context, tenantID uuid.UUID, userID uint64) (*entity.TenantUser, error)
	FindF0ByTenant(ctx context.Context, tenantID uuid.UUID) (*entity.TenantUser, error)
	FindChildren(ctx context.Context, parentID uuid.UUID) ([]*entity.TenantUser, error)
	FindChildrenByParentIDs(ctx context.Context, parentIDs []uuid.UUID) ([]*entity.TenantUser, error)
}

type UserRepository interface {
	FindByID(ctx context.Context, id uint64) (*entity.User, error)
}

type tenantUserRepository struct {
	db database.DBTX
}

func NewTenantUserRepository(db database.DBTX) TenantUserRepository {
	return &tenantUserRepository{db: db}
}

func (r *tenantUserRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var user entity.TenantUser
	err := executor.QueryRow(ctx, queryTenantUserFindByID, id).Scan(
		&user.ID,
		&user.TenantID,
		&user.UserID,
		&user.ExternalUserUUID,
		&user.Role,
		&user.ReferralCode,
		&user.ParentTenantUserID,
		&user.TreePath,
		&user.LinkedAt,
		&user.Status,
		&user.CreatedAt,
		&user.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

func (r *tenantUserRepository) FindByExternalUUID(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var user entity.TenantUser
	err := executor.QueryRow(ctx, queryTenantUserFindByExternalUUID, tenantID, externalUUID).Scan(
		&user.ID,
		&user.TenantID,
		&user.UserID,
		&user.ExternalUserUUID,
		&user.Role,
		&user.ReferralCode,
		&user.ParentTenantUserID,
		&user.TreePath,
		&user.LinkedAt,
		&user.Status,
		&user.CreatedAt,
		&user.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

func (r *tenantUserRepository) FindByReferralCode(ctx context.Context, tenantID uuid.UUID, referralCode string) (*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var user entity.TenantUser
	err := executor.QueryRow(ctx, queryTenantUserFindByReferralCode, tenantID, strings.TrimSpace(referralCode)).Scan(
		&user.ID,
		&user.TenantID,
		&user.UserID,
		&user.ExternalUserUUID,
		&user.Role,
		&user.ReferralCode,
		&user.ParentTenantUserID,
		&user.TreePath,
		&user.LinkedAt,
		&user.Status,
		&user.CreatedAt,
		&user.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

func (r *tenantUserRepository) Create(ctx context.Context, user *entity.TenantUser) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if user.ID == uuid.Nil {
		user.ID = uuid.New()
	}
	now := time.Now().UTC()
	if user.CreatedAt.IsZero() {
		user.CreatedAt = now
	}
	user.UpdatedAt = now

	return executor.QueryRow(ctx, queryTenantUserCreate,
		user.ID,
		user.TenantID,
		user.UserID,
		user.ExternalUserUUID,
		user.Role,
		user.ReferralCode,
		user.ParentTenantUserID,
		user.TreePath,
		user.LinkedAt,
		user.Status,
		user.CreatedAt,
		user.UpdatedAt,
	).Scan(&user.CreatedAt, &user.UpdatedAt)
}

func (r *tenantUserRepository) Update(ctx context.Context, user *entity.TenantUser) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	user.UpdatedAt = time.Now().UTC()
	cmd, err := executor.Exec(ctx, queryTenantUserUpdate,
		user.TenantID,
		user.UserID,
		user.ExternalUserUUID,
		user.Role,
		user.ReferralCode,
		user.ParentTenantUserID,
		user.TreePath,
		user.LinkedAt,
		user.Status,
		user.UpdatedAt,
		user.ID,
	)
	if err != nil {
		return err
	}
	if cmd.RowsAffected() == 0 {
		return ErrTenantUserNotFound
	}
	return nil
}

func (r *tenantUserRepository) FindByUserID(ctx context.Context, tenantID uuid.UUID, userID uint64) (*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var user entity.TenantUser
	err := executor.QueryRow(ctx, queryTenantUserFindByUserID, tenantID, userID).Scan(
		&user.ID,
		&user.TenantID,
		&user.UserID,
		&user.ExternalUserUUID,
		&user.Role,
		&user.ReferralCode,
		&user.ParentTenantUserID,
		&user.TreePath,
		&user.LinkedAt,
		&user.Status,
		&user.CreatedAt,
		&user.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

func (r *tenantUserRepository) FindF0ByTenant(ctx context.Context, tenantID uuid.UUID) (*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var user entity.TenantUser
	err := executor.QueryRow(ctx, queryTenantUserFindF0ByTenant, tenantID).Scan(
		&user.ID,
		&user.TenantID,
		&user.UserID,
		&user.ExternalUserUUID,
		&user.Role,
		&user.ReferralCode,
		&user.ParentTenantUserID,
		&user.TreePath,
		&user.LinkedAt,
		&user.Status,
		&user.CreatedAt,
		&user.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

func (r *tenantUserRepository) FindChildren(ctx context.Context, parentID uuid.UUID) ([]*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	rows, err := executor.Query(ctx, queryTenantUserFindChildren, parentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var users []*entity.TenantUser
	for rows.Next() {
		var user entity.TenantUser
		if err := rows.Scan(
			&user.ID,
			&user.TenantID,
			&user.UserID,
			&user.ExternalUserUUID,
			&user.Role,
			&user.ReferralCode,
			&user.ParentTenantUserID,
			&user.TreePath,
			&user.LinkedAt,
			&user.Status,
			&user.CreatedAt,
			&user.UpdatedAt,
		); err != nil {
			return nil, err
		}
		users = append(users, &user)
	}
	return users, rows.Err()
}

func (r *tenantUserRepository) FindChildrenByParentIDs(ctx context.Context, parentIDs []uuid.UUID) ([]*entity.TenantUser, error) {
	if len(parentIDs) == 0 {
		return nil, nil
	}
	executor := database.ResolveExecutor(ctx, r.db, nil)
	rows, err := executor.Query(ctx, queryTenantUserFindChildrenByParentIDs, parentIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var users []*entity.TenantUser
	for rows.Next() {
		var user entity.TenantUser
		if err := rows.Scan(
			&user.ID,
			&user.TenantID,
			&user.UserID,
			&user.ExternalUserUUID,
			&user.Role,
			&user.ReferralCode,
			&user.ParentTenantUserID,
			&user.TreePath,
			&user.LinkedAt,
			&user.Status,
			&user.CreatedAt,
			&user.UpdatedAt,
		); err != nil {
			return nil, err
		}
		users = append(users, &user)
	}
	return users, rows.Err()
}

// --- UserRepository ---

type userRepository struct {
	db database.DBTX
}

func NewUserRepository(db database.DBTX) UserRepository {
	return &userRepository{db: db}
}

func (r *userRepository) FindByID(ctx context.Context, id uint64) (*entity.User, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var user entity.User
	err := executor.QueryRow(ctx, queryUserFindByID, id).Scan(
		&user.ID,
		&user.Name,
		&user.Email,
		&user.EmailVerified,
		&user.Status,
	)
	if err != nil {
		return nil, err
	}
	return &user, nil
}
