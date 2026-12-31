package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

const (
	queryTenantUserSelect = `
		SELECT tu.id, tu.tenant_id, tu.user_id, tu.external_user_uuid, tu.role,
		       tu.parent_tenant_user_id, tu.tree_path, tu.linked_at, tu.status, tu.created_at, tu.updated_at,
		       COALESCE(NULLIF(tu.display_name, ''), tu.external_user_uuid), COALESCE(u.email, ''), COALESCE(tu.contact_email, ''),
		       COALESCE((SELECT account_number FROM trading_accounts ta WHERE ta.tenant_user_id = tu.id LIMIT 1), '')
		FROM tenant_users tu
		LEFT JOIN users u ON u.id = tu.user_id
	`

	queryTenantUserFindByID = queryTenantUserSelect + `
		WHERE tu.id = $1
		LIMIT 1
	`

	queryTenantUserFindByExternalUUID = queryTenantUserSelect + `
		WHERE tu.tenant_id = $1 AND tu.external_user_uuid = $2
		LIMIT 1
	`

	queryTenantUserCreate = `
		INSERT INTO tenant_users (
			id, tenant_id, user_id, external_user_uuid, role,
			parent_tenant_user_id, tree_path, linked_at, status, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		RETURNING created_at, updated_at
	`

	queryTenantUserFindChildren = queryTenantUserSelect + `
		WHERE tu.parent_tenant_user_id = $1
		ORDER BY tu.created_at ASC
	`

	queryTenantUserFindChildrenByParentIDs = queryTenantUserSelect + `
		WHERE tu.parent_tenant_user_id = ANY($1)
		ORDER BY tu.created_at ASC
	`

	queryTenantUserFindDirectTraders = queryTenantUserSelect + `
		WHERE tu.parent_tenant_user_id = $1 AND tu.role = '` + entity.RoleF2 + `'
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
	TreeHistoryRepository
	// IsActive is true only while the membership, its user and its tenant are all ACTIVE.
	IsActive(ctx context.Context, id uuid.UUID) (bool, error)
	FindByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error)
	FindByExternalUUID(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error)
	Create(ctx context.Context, user *entity.TenantUser) error
	FindChildren(ctx context.Context, parentID uuid.UUID) ([]*entity.TenantUser, error)
	FindChildrenByParentIDs(ctx context.Context, parentIDs []uuid.UUID) ([]*entity.TenantUser, error)
	// FindDirectTraders lists the F2s of an F0 who have no F1.
	FindDirectTraders(ctx context.Context, f0ID uuid.UUID) ([]*entity.TenantUser, error)
	// LoadTotals fills TotalLots, TotalCommission and their branch views, which every other lookup leaves at zero. With an f0
	// only the trades split under him count.
	LoadTotals(ctx context.Context, f0 *uuid.UUID, users ...*entity.TenantUser) error
	// LoadViewerIncome fills ViewerCommission with what the F0 got from each node. On F1 nodes it also fills BranchRebate and
	// makes TotalLots and TotalCommission cover the same trades: call it after LoadTotals.
	LoadViewerIncome(ctx context.Context, f0 *entity.TenantUser, nodes ...*entity.TenantUser) error
	// LoadFlows fills Flow on downline nodes from the trades that paid the viewer, all time.
	LoadFlows(ctx context.Context, viewer *entity.TenantUser, nodes ...*entity.TenantUser) error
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

func (r *tenantUserRepository) IsActive(ctx context.Context, id uuid.UUID) (bool, error) {
	var active bool
	err := database.ResolveExecutor(ctx, r.db, nil).QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM tenant_users tu
			JOIN users u ON u.id = tu.user_id
			JOIN tenants t ON t.id = tu.tenant_id
			WHERE tu.id = $1 AND tu.status = 'ACTIVE' AND u.status = 'ACTIVE' AND t.status = 'ACTIVE'
		)`, id).Scan(&active)
	return active, err
}

func (r *tenantUserRepository) FindByExternalUUID(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	return scanTenantUserRow(executor.QueryRow(ctx, queryTenantUserFindByExternalUUID, tenantID, externalUUID))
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
		user.ParentTenantUserID,
		user.TreePath,
		user.LinkedAt,
		user.Status,
		user.CreatedAt,
		user.UpdatedAt,
	).Scan(&user.CreatedAt, &user.UpdatedAt)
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

func (r *tenantUserRepository) FindDirectTraders(ctx context.Context, f0ID uuid.UUID) ([]*entity.TenantUser, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	rows, err := executor.Query(ctx, queryTenantUserFindDirectTraders, f0ID)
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
		&user.ParentTenantUserID,
		&user.TreePath,
		&user.LinkedAt,
		&user.Status,
		&user.CreatedAt,
		&user.UpdatedAt,
		&user.UserName,
		&user.UserEmail,
		&user.ContactEmail,
		&user.AccountNumber,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantUserNotFound
		}
		return nil, err
	}
	// The placeholder address of a client who never signed in is nobody's to see.
	if user.SignedIn = !contracts.IsUnclaimedEmail(user.UserEmail); !user.SignedIn {
		user.UserEmail = ""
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
