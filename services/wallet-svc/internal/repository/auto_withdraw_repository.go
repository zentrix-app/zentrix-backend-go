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
	queryAutoWithdrawSelect = `
		SELECT tenant_id, tenant_user_id, enabled, threshold, user_wallet_id, updated_at, last_attempt_at, last_error, updated_by_admin
		FROM auto_withdraw_configs`

	queryAutoWithdrawFind = queryAutoWithdrawSelect + `
		WHERE tenant_id = $1 AND tenant_user_id = $2
		LIMIT 1
	`

	queryAutoWithdrawUpsert = `
		INSERT INTO auto_withdraw_configs (
			tenant_id, tenant_user_id, enabled, threshold, user_wallet_id, created_at, updated_at, updated_by_admin
		) VALUES ($1, $2, $3, $4, $5, $6, $6, $7)
		ON CONFLICT (tenant_id, tenant_user_id) DO UPDATE SET
			enabled = EXCLUDED.enabled,
			threshold = EXCLUDED.threshold,
			user_wallet_id = EXCLUDED.user_wallet_id,
			updated_at = EXCLUDED.updated_at,
			updated_by_admin = EXCLUDED.updated_by_admin,
			-- Saving new settings lets a failed attempt be retried the same day; a success is kept.
			last_attempt_at = CASE WHEN auto_withdraw_configs.last_error IS NULL THEN auto_withdraw_configs.last_attempt_at END,
			last_error = NULL
		RETURNING tenant_id, tenant_user_id, enabled, threshold, user_wallet_id, updated_at, last_attempt_at, last_error, updated_by_admin
	`

	queryAutoWithdrawFindForUpdate = queryAutoWithdrawSelect + `
		WHERE tenant_id = $1 AND tenant_user_id = $2
		FOR UPDATE
	`

	// Only a cheap pre-filter: every condition is checked again under the user's lock.
	queryAutoWithdrawDue = `
		SELECT c.tenant_id, c.tenant_user_id
		FROM auto_withdraw_configs c
		JOIN wallet_accounts w ON w.tenant_id = c.tenant_id AND w.tenant_user_id = c.tenant_user_id AND w.currency = $4
		JOIN tenant_users tu ON tu.id = c.tenant_user_id AND tu.status = 'ACTIVE'
		JOIN tenants t ON t.id = c.tenant_id AND t.status = 'ACTIVE'
		WHERE c.enabled
		  AND (c.last_attempt_at IS NULL OR c.last_attempt_at < $1)
		  AND c.tenant_user_id > $2
		  AND w.status = '` + entity.WalletStatusActive + `'
		  AND w.available_balance >= c.threshold
		  AND NOT EXISTS (
			  SELECT 1 FROM withdrawals wd
			  WHERE wd.tenant_id = c.tenant_id AND wd.tenant_user_id = c.tenant_user_id AND wd.status = ANY($5)
		  )
		ORDER BY c.tenant_user_id
		LIMIT $3
	`

	queryAutoWithdrawMarkAttempt = `
		UPDATE auto_withdraw_configs
		SET last_attempt_at = $3, last_error = $4
		WHERE tenant_id = $1 AND tenant_user_id = $2 AND (last_attempt_at IS NULL OR last_attempt_at < $5)
	`
)

type AutoWithdrawRepository interface {
	Find(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.AutoWithdrawConfig, error)
	Upsert(ctx context.Context, cfg *entity.AutoWithdrawConfig) (*entity.AutoWithdrawConfig, error)
	// FindForUpdate row-locks the config; call inside a transaction.
	FindForUpdate(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.AutoWithdrawConfig, error)
	// ListDue pages, in tenant user order after the given ID, through users who may withdraw and have no attempt since dayStart.
	ListDue(ctx context.Context, dayStart time.Time, after uuid.UUID, limit int) ([]AutoWithdrawKey, error)
	// MarkAttempt records the first attempt since dayStart; a nil lastError means it created a withdrawal.
	MarkAttempt(ctx context.Context, key AutoWithdrawKey, dayStart, at time.Time, lastError *string) error
}

// AutoWithdrawKey identifies one user's auto-withdraw config.
type AutoWithdrawKey struct {
	TenantID     uuid.UUID
	TenantUserID uuid.UUID
}

type autoWithdrawRepository struct {
	db database.DBTX
}

func NewAutoWithdrawRepository(db database.DBTX) AutoWithdrawRepository {
	return &autoWithdrawRepository{db: db}
}

func scanAutoWithdrawConfig(s rowScanner) (*entity.AutoWithdrawConfig, error) {
	var cfg entity.AutoWithdrawConfig
	var updatedAt time.Time
	if err := s.Scan(
		&cfg.TenantID,
		&cfg.TenantUserID,
		&cfg.Enabled,
		&cfg.Threshold,
		&cfg.UserWalletID,
		&updatedAt,
		&cfg.LastAttemptAt,
		&cfg.LastError,
		&cfg.UpdatedByAdmin,
	); err != nil {
		return nil, err
	}
	cfg.UpdatedAt = &updatedAt
	return &cfg, nil
}

func (r *autoWithdrawRepository) Find(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.AutoWithdrawConfig, error) {
	return r.findOne(ctx, queryAutoWithdrawFind, tenantID, tenantUserID)
}

func (r *autoWithdrawRepository) FindForUpdate(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.AutoWithdrawConfig, error) {
	return r.findOne(ctx, queryAutoWithdrawFindForUpdate, tenantID, tenantUserID)
}

func (r *autoWithdrawRepository) ListDue(ctx context.Context, dayStart time.Time, after uuid.UUID, limit int) ([]AutoWithdrawKey, error) {
	rows, err := database.ResolveExecutor(ctx, r.db, nil).Query(ctx, queryAutoWithdrawDue,
		dayStart, after, limit, contracts.CurrencyUSD, entity.InFlightWithdrawalStatuses)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[AutoWithdrawKey])
}

func (r *autoWithdrawRepository) MarkAttempt(ctx context.Context, key AutoWithdrawKey, dayStart, at time.Time, lastError *string) error {
	_, err := database.ResolveExecutor(ctx, r.db, nil).Exec(ctx, queryAutoWithdrawMarkAttempt, key.TenantID, key.TenantUserID, at, lastError, dayStart)
	return err
}

func (r *autoWithdrawRepository) findOne(ctx context.Context, query string, tenantID, tenantUserID uuid.UUID) (*entity.AutoWithdrawConfig, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	cfg, err := scanAutoWithdrawConfig(executor.QueryRow(ctx, query, tenantID, tenantUserID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return cfg, nil
}

func (r *autoWithdrawRepository) Upsert(ctx context.Context, cfg *entity.AutoWithdrawConfig) (*entity.AutoWithdrawConfig, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	now := time.Now().UTC()
	return scanAutoWithdrawConfig(executor.QueryRow(ctx, queryAutoWithdrawUpsert,
		cfg.TenantID,
		cfg.TenantUserID,
		cfg.Enabled,
		cfg.Threshold,
		cfg.UserWalletID,
		now,
		cfg.UpdatedByAdmin,
	))
}
