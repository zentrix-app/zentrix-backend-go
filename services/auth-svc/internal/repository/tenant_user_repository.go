package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
)

const (
	queryTenantUserFindByID = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, tree_path, status, created_at, updated_at
		FROM tenant_users
		WHERE id = $1
		LIMIT 1
	`
	queryTenantUserFindByExternalUUID = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, tree_path, status, created_at, updated_at
		FROM tenant_users
		WHERE tenant_id = $1 AND external_user_uuid = $2
		LIMIT 1
	`
	queryTenantUserFindByUserID = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, tree_path, status, created_at, updated_at
		FROM tenant_users
		WHERE tenant_id = $1 AND user_id = $2
		LIMIT 1
	`
	queryTenantUserCreate = `
		INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role, tree_path, status, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING created_at, updated_at
	`
	queryTenantUserUpdate = `
		UPDATE tenant_users
		SET tenant_id = $1, user_id = $2, external_user_uuid = $3, role = $4, tree_path = $5, status = $6, updated_at = $7
		WHERE id = $8
	`
)

// TenantUserRepository defines persistence operations for TenantUser memberships.
type TenantUserRepository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error)
	FindByExternalUUID(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error)
	FindByUserID(ctx context.Context, tenantID uuid.UUID, userID uint64) (*entity.TenantUser, error)
	Create(ctx context.Context, tu *entity.TenantUser) error
	CreateMembership(ctx context.Context, user *entity.User, membership *entity.TenantUser) error
	Update(ctx context.Context, tu *entity.TenantUser) error
}

type tenantUserRepository struct {
	db database.DBTX
}

// NewTenantUserRepository creates a pgx-backed TenantUserRepository.
func NewTenantUserRepository(db database.DBTX) TenantUserRepository {
	return &tenantUserRepository{db: db}
}

func (r *tenantUserRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	row := executor.QueryRow(ctx, queryTenantUserFindByID, id)
	tu, err := scanTenantUser(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantUserNotFound
		}
		return nil, err
	}
	return tu, nil
}

func (r *tenantUserRepository) FindByExternalUUID(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	row := executor.QueryRow(ctx, queryTenantUserFindByExternalUUID, tenantID, externalUUID)
	tu, err := scanTenantUser(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantUserNotFound
		}
		return nil, err
	}
	return tu, nil
}

func (r *tenantUserRepository) FindByUserID(ctx context.Context, tenantID uuid.UUID, userID uint64) (*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	row := executor.QueryRow(ctx, queryTenantUserFindByUserID, tenantID, userID)
	tu, err := scanTenantUser(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantUserNotFound
		}
		return nil, err
	}
	return tu, nil
}

func (r *tenantUserRepository) Create(ctx context.Context, tu *entity.TenantUser) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if tu.ID == uuid.Nil {
		tu.ID = uuid.New()
	}
	now := time.Now().UTC()
	if tu.CreatedAt.IsZero() {
		tu.CreatedAt = now
	}
	tu.UpdatedAt = now
	err := executor.QueryRow(ctx, queryTenantUserCreate,
		tu.ID,
		tu.TenantID,
		tu.UserID,
		tu.ExternalUserUUID,
		tu.Role,
		tu.TreePath,
		tu.Status,
		tu.CreatedAt,
		tu.UpdatedAt,
	).Scan(&tu.CreatedAt, &tu.UpdatedAt)
	if err != nil {
		if IsUniqueViolation(err) {
			return ErrDuplicate
		}
		return err
	}
	return nil
}

func (r *tenantUserRepository) CreateMembership(ctx context.Context, user *entity.User, membership *entity.TenantUser) error {
	runTx := func(fn func(txCtx context.Context) error) error {
		if database.TxFromContext(ctx) != nil {
			return fn(ctx)
		}
		if transactor, ok := r.db.(database.Transactor); ok {
			return database.WithinTransaction(ctx, transactor, fn)
		}
		return fn(ctx)
	}

	err := runTx(func(txCtx context.Context) error {
		txExecutor := database.ResolveExecutor(txCtx, r.db, nil)
		if user.ID == 0 {
			now := time.Now().UTC()
			if user.CreatedAt.IsZero() {
				user.CreatedAt = now
			}
			user.UpdatedAt = now
			err := txExecutor.QueryRow(txCtx, queryUserCreate,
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

		return txExecutor.QueryRow(txCtx, queryTenantUserCreate,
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
	if IsUniqueViolation(err) {
		return ErrDuplicate
	}
	return err
}

func (r *tenantUserRepository) Update(ctx context.Context, tu *entity.TenantUser) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	tu.UpdatedAt = time.Now().UTC()
	cmd, err := executor.Exec(ctx, queryTenantUserUpdate,
		tu.TenantID,
		tu.UserID,
		tu.ExternalUserUUID,
		tu.Role,
		tu.TreePath,
		tu.Status,
		tu.UpdatedAt,
		tu.ID,
	)
	if err != nil {
		if IsUniqueViolation(err) {
			return ErrDuplicate
		}
		return err
	}
	if cmd.RowsAffected() == 0 {
		return ErrTenantUserNotFound
	}
	return nil
}
