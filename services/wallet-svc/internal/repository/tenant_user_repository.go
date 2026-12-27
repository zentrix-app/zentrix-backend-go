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
	queryTenantUserSelect = `
		SELECT tu.id, tu.tenant_id, tu.user_id, tu.external_user_uuid, tu.role, tu.referral_code,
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

	queryTenantUserFindByReferralCode = queryTenantUserSelect + `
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

	queryTenantUserPlace = `
		UPDATE tenant_users
		SET role = $2, referral_code = $3, parent_tenant_user_id = $4, tree_path = $5, linked_at = $6, updated_at = $7
		WHERE id = $1 AND parent_tenant_user_id IS NULL AND linked_at IS NULL AND role <> '` + entity.RoleF0 + `'
	`

	queryTenantUserFindByUserID = queryTenantUserSelect + `
		WHERE tu.tenant_id = $1 AND tu.user_id = $2
		LIMIT 1
	`

	queryTenantUserFindF0ByTenant = queryTenantUserSelect + `
		WHERE tu.tenant_id = $1 AND tu.role = '` + entity.RoleF0 + `'
		LIMIT 1
	`

	queryTenantUserFindChildren = queryTenantUserSelect + `
		WHERE tu.parent_tenant_user_id = $1
		ORDER BY tu.created_at ASC
	`

	queryTenantUserFindChildrenByParentIDs = queryTenantUserSelect + `
		WHERE tu.parent_tenant_user_id = ANY($1)
		ORDER BY tu.created_at ASC
	`

	queryTenantUserFindUnlinked = queryTenantUserSelect + `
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
	TreeHistoryRepository
	// IsActive is true only while the membership, its user and its tenant are all ACTIVE.
	IsActive(ctx context.Context, id uuid.UUID) (bool, error)
	FindByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error)
	FindByExternalUUID(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error)
	FindByReferralCode(ctx context.Context, tenantID uuid.UUID, referralCode string) (*entity.TenantUser, error)
	Create(ctx context.Context, user *entity.TenantUser) error
	// Place writes a member's position in the tree once; a member who already has one gives ErrMemberAlreadyPlaced.
	Place(ctx context.Context, user *entity.TenantUser) error
	FindByUserID(ctx context.Context, tenantID uuid.UUID, userID uint64) (*entity.TenantUser, error)
	FindF0ByTenant(ctx context.Context, tenantID uuid.UUID) (*entity.TenantUser, error)
	FindChildren(ctx context.Context, parentID uuid.UUID) ([]*entity.TenantUser, error)
	FindChildrenByParentIDs(ctx context.Context, parentIDs []uuid.UUID) ([]*entity.TenantUser, error)
	FindUnlinkedByTenant(ctx context.Context, tenantID uuid.UUID) ([]*entity.TenantUser, error)
	// LoadTotals fills TotalLots, TotalCommission and their branch views, which every other lookup leaves at zero.
	LoadTotals(ctx context.Context, users ...*entity.TenantUser) error
	// LoadViewerIncome fills ViewerCommission, and BranchRebate on F1 nodes, with what the F0 may see of each node.
	LoadViewerIncome(ctx context.Context, f0 *entity.TenantUser, nodes ...*entity.TenantUser) error
	// IncomeFrom totals the own trades of each member, and the viewer's commission on them, since that member linked; one without
	// trades is absent.
	IncomeFrom(ctx context.Context, viewer *entity.TenantUser, members []*entity.TenantUser) (map[uuid.UUID]TradeIncome, error)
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

func (r *tenantUserRepository) Place(ctx context.Context, user *entity.TenantUser) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	user.UpdatedAt = time.Now().UTC()
	cmd, err := executor.Exec(ctx, queryTenantUserPlace,
		user.ID,
		user.Role,
		user.ReferralCode,
		user.ParentTenantUserID,
		user.TreePath,
		user.LinkedAt,
		user.UpdatedAt,
	)
	if err != nil {
		return err
	}
	if cmd.RowsAffected() == 0 {
		return ErrMemberAlreadyPlaced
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
		&user.ContactEmail,
		&user.AccountNumber,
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
