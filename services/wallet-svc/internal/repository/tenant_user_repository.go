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
	queryTenantUserSelectEnriched = `
		SELECT tu.id, tu.tenant_id, tu.user_id, tu.external_user_uuid, tu.role, tu.referral_code,
		       tu.parent_tenant_user_id, tu.tree_path, tu.linked_at, tu.status, tu.created_at, tu.updated_at,
		       COALESCE(u.name, ''), COALESCE(u.email, ''),
		       COALESCE((SELECT account_number FROM trading_accounts ta WHERE ta.tenant_user_id = tu.id LIMIT 1), ''),
		       COALESCE((SELECT SUM(t.lots) FROM transactions t JOIN trading_accounts ta ON t.trading_account_id = ta.id WHERE (ta.tenant_user_id = tu.id OR (tu.role = 'F1' AND ta.tenant_user_id IN (SELECT id FROM tenant_users WHERE parent_tenant_user_id = tu.id))) AND t.type = 'TRADE'), 0),
		       COALESCE((SELECT SUM(ct.commission_amount) FROM commission_transactions ct WHERE ct.beneficiary_tenant_user_id = tu.id AND ct.status = 'POSTED'), 0)
		FROM tenant_users tu
		LEFT JOIN users u ON u.id = tu.user_id
	`

	queryTenantUserFindByID = queryTenantUserSelectEnriched + `
		WHERE tu.id = $1
		LIMIT 1
	`

	queryTenantUserFindByExternalUUID = queryTenantUserSelectEnriched + `
		WHERE tu.tenant_id = $1 AND tu.external_user_uuid = $2
		LIMIT 1
	`

	queryTenantUserFindByReferralCode = queryTenantUserSelectEnriched + `
		WHERE tu.tenant_id = $1 AND UPPER(tu.referral_code) = UPPER($2)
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

	queryTenantUserFindByUserID = queryTenantUserSelectEnriched + `
		WHERE tu.tenant_id = $1 AND tu.user_id = $2
		LIMIT 1
	`

	queryTenantUserFindF0ByTenant = queryTenantUserSelectEnriched + `
		WHERE tu.tenant_id = $1 AND tu.role = '` + entity.RoleF0 + `'
		LIMIT 1
	`

	queryTenantUserFindChildren = queryTenantUserSelectEnriched + `
		WHERE tu.parent_tenant_user_id = $1
		ORDER BY tu.created_at ASC
	`

	queryTenantUserFindChildrenByParentIDs = queryTenantUserSelectEnriched + `
		WHERE tu.parent_tenant_user_id = ANY($1)
		ORDER BY tu.created_at ASC
	`

	queryTenantUserFindUnlinked = queryTenantUserSelectEnriched + `
		WHERE tu.tenant_id = $1 AND tu.parent_tenant_user_id IS NULL AND tu.role = '` + entity.RoleF2 + `'
		ORDER BY tu.created_at ASC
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
	FindUnlinkedByTenant(ctx context.Context, tenantID uuid.UUID) ([]*entity.TenantUser, error)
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
	return scanTenantUserRow(executor.QueryRow(ctx, queryTenantUserFindByID, id))
}

func (r *tenantUserRepository) FindByExternalUUID(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	return scanTenantUserRow(executor.QueryRow(ctx, queryTenantUserFindByExternalUUID, tenantID, externalUUID))
}

func (r *tenantUserRepository) FindByReferralCode(ctx context.Context, tenantID uuid.UUID, referralCode string) (*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	return scanTenantUserRow(executor.QueryRow(ctx, queryTenantUserFindByReferralCode, tenantID, strings.TrimSpace(referralCode)))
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
	return scanTenantUserRow(executor.QueryRow(ctx, queryTenantUserFindByUserID, tenantID, userID))
}

func (r *tenantUserRepository) FindF0ByTenant(ctx context.Context, tenantID uuid.UUID) (*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	return scanTenantUserRow(executor.QueryRow(ctx, queryTenantUserFindF0ByTenant, tenantID))
}

func (r *tenantUserRepository) FindChildren(ctx context.Context, parentID uuid.UUID) ([]*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	rows, err := executor.Query(ctx, queryTenantUserFindChildren, parentID)
	if err != nil {
		return nil, err
	}
	return scanTenantUserRows(rows)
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
	return scanTenantUserRows(rows)
}

func (r *tenantUserRepository) FindUnlinkedByTenant(ctx context.Context, tenantID uuid.UUID) ([]*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	rows, err := executor.Query(ctx, queryTenantUserFindUnlinked, tenantID)
	if err != nil {
		return nil, err
	}
	return scanTenantUserRows(rows)
}

func scanTenantUserRow(row interface{ Scan(...any) error }) (*entity.TenantUser, error) {
	var user entity.TenantUser
	err := row.Scan(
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
		&user.UserName,
		&user.UserEmail,
		&user.AccountNumber,
		&user.TotalLots,
		&user.TotalCommission,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

func scanTenantUserRows(rows pgx.Rows) ([]*entity.TenantUser, error) {
	defer rows.Close()
	var users []*entity.TenantUser
	for rows.Next() {
		user, err := scanTenantUserRow(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, user)
	}
	return users, rows.Err()
}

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
