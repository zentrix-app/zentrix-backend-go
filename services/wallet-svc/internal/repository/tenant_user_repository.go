package repository

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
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

	// queryTenantUserTotals visits a member and, for an F1, its downline; each scalar subquery is driven by an index on one owner.
	// Lots follow the account's owner. Branch lots follow the trade's own owner, the account's only when it has none,
	// and count a non-F1 owner only from its link time on. An F2's branch commission follows the same rule: what he earned
	// under an earlier F1 is not the current one's to see. Clawbacks keep the close time of their trade.
	queryTenantUserTotals = `
		SELECT m.id, COALESCE(x.total, 0), COALESCE(x.branch, 0),
		       COALESCE((SELECT SUM(ct.commission_amount) FROM commission_transactions ct WHERE ct.beneficiary_tenant_user_id = m.id AND ct.status = 'POSTED'), 0),
		       CASE WHEN m.role = 'F2' THEN COALESCE((
		            SELECT SUM(ct.commission_amount) FROM commission_transactions ct JOIN transactions t ON t.id = ct.transaction_id
		            WHERE ct.beneficiary_tenant_user_id = m.id AND ct.status = 'POSTED' AND t.close_time >= date_trunc('second', m.linked_at)), 0) END
		FROM tenant_users m
		CROSS JOIN LATERAL (
			SELECT SUM(l.total) AS total, SUM(l.branch) AS branch
			FROM (
				SELECT m.id, m.role, m.linked_at
				UNION ALL
				SELECT c.id, c.role, c.linked_at FROM tenant_users c
				WHERE m.role = 'F1' AND c.parent_tenant_user_id = m.id AND c.id <> m.id
			) o
			CROSS JOIN LATERAL (
				SELECT (SELECT SUM(t.lots) FROM trading_accounts ta JOIN transactions t ON t.trading_account_id = ta.id
				        WHERE ta.tenant_user_id = o.id AND t.type = 'TRADE') AS total,
				       (SELECT SUM(b.lots) FROM (
				            SELECT t.lots, t.close_time FROM transactions t
				            WHERE t.tenant_user_id = o.id AND t.type = 'TRADE'
				            UNION ALL
				            SELECT t.lots, t.close_time FROM trading_accounts ta JOIN transactions t ON t.trading_account_id = ta.id
				            WHERE ta.tenant_user_id = o.id AND t.tenant_user_id IS NULL AND t.type = 'TRADE'
				        ) b WHERE o.role = 'F1' OR b.close_time >= date_trunc('second', o.linked_at)) AS branch
			) l
		) x
		WHERE m.id = ANY($1)
	`

	// queryViewerIncome covers, per node, its own trades and those of its downline, each owner from its link time on
	// (a member who never linked: all of them). A clawback keeps the close time of its trade, so both count or neither does.
	// Each step is driven by an index on one owner or trade; IS NOT DISTINCT FROM keeps the tenant check from pulling in a tenant-wide index.
	queryViewerIncome = `
		SELECT o.node_id, COALESCE(SUM(x.rebate), 0), COALESCE(SUM(x.commission), 0)
		FROM (
			SELECT id AS node_id, id, COALESCE(date_trunc('second', linked_at), '-infinity') AS since
			FROM tenant_users WHERE id = ANY($3) AND tenant_id = $1
			UNION ALL
			SELECT parent_tenant_user_id, id, date_trunc('second', linked_at)
			FROM tenant_users WHERE parent_tenant_user_id = ANY($3) AND tenant_id = $1 AND id <> parent_tenant_user_id
		) o
		CROSS JOIN LATERAL (
			SELECT SUM(t.rebate_usd) AS rebate,
			       SUM((SELECT SUM(ct.commission_amount) FROM commission_transactions ct
			            WHERE ct.transaction_id = t.id AND ct.beneficiary_tenant_user_id IS NOT DISTINCT FROM $2 AND ct.status = 'POSTED')) AS commission
			FROM (
				SELECT id, tenant_id, status, close_time, rebate_usd FROM transactions WHERE tenant_user_id = o.id
				UNION ALL
				SELECT t.id, t.tenant_id, t.status, t.close_time, t.rebate_usd
				FROM trading_accounts ta JOIN transactions t ON t.trading_account_id = ta.id
				WHERE ta.tenant_user_id = o.id AND t.tenant_user_id IS NULL
			) t
			WHERE t.tenant_id IS NOT DISTINCT FROM $1 AND t.status = 'PROCESSED' AND t.close_time >= o.since
		) x
		GROUP BY o.node_id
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

func (r *tenantUserRepository) LoadTotals(ctx context.Context, users ...*entity.TenantUser) error {
	if len(users) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(users))
	byID := make(map[uuid.UUID][]*entity.TenantUser, len(users))
	for i, u := range users {
		ids[i] = u.ID
		byID[u.ID] = append(byID[u.ID], u)
	}
	rows, err := database.ResolveExecutor(ctx, r.db, nil).Query(ctx, queryTenantUserTotals, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var total, branch, commission decimal.Decimal
		var branchCommission *decimal.Decimal
		if err := rows.Scan(&id, &total, &branch, &commission, &branchCommission); err != nil {
			return err
		}
		if branchCommission == nil { // only an F2 can have earned under another F1
			branchCommission = &commission
		}
		for _, u := range byID[id] {
			u.TotalLots, u.BranchLots, u.TotalCommission, u.BranchCommission = total, branch, commission, *branchCommission
		}
	}
	return rows.Err()
}

func (r *tenantUserRepository) LoadViewerIncome(ctx context.Context, f0 *entity.TenantUser, nodes ...*entity.TenantUser) error {
	if len(nodes) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(nodes))
	for i, n := range nodes {
		ids[i] = n.ID
	}
	rows, err := database.ResolveExecutor(ctx, r.db, nil).Query(ctx, queryViewerIncome, f0.TenantID, f0.ID, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	type income struct{ rebate, commission decimal.Decimal }
	byID := make(map[uuid.UUID]income, len(nodes))
	for rows.Next() {
		var id uuid.UUID
		var in income
		if err := rows.Scan(&id, &in.rebate, &in.commission); err != nil {
			return err
		}
		byID[id] = in
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, n := range nodes {
		in := byID[n.ID] // no trades is a real zero
		n.ViewerCommission = &in.commission
		if n.Role == entity.RoleF1 {
			n.BranchRebate = &in.rebate
		}
	}
	return nil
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
