package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

const (
	queryAutoWithdrawFind = `
		SELECT tenant_id, tenant_user_id, enabled, threshold, user_wallet_id, updated_at
		FROM auto_withdraw_configs
		WHERE tenant_id = $1 AND tenant_user_id = $2
		LIMIT 1
	`

	queryAutoWithdrawUpsert = `
		INSERT INTO auto_withdraw_configs (
			tenant_id, tenant_user_id, enabled, threshold, user_wallet_id, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $6)
		ON CONFLICT (tenant_id, tenant_user_id) DO UPDATE SET
			enabled = EXCLUDED.enabled,
			threshold = EXCLUDED.threshold,
			user_wallet_id = EXCLUDED.user_wallet_id,
			updated_at = EXCLUDED.updated_at
		RETURNING tenant_id, tenant_user_id, enabled, threshold, user_wallet_id, updated_at
	`
)

type AutoWithdrawRepository interface {
	Find(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.AutoWithdrawConfig, error)
	Upsert(ctx context.Context, cfg *entity.AutoWithdrawConfig) (*entity.AutoWithdrawConfig, error)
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
	); err != nil {
		return nil, err
	}
	cfg.UpdatedAt = &updatedAt
	return &cfg, nil
}

func (r *autoWithdrawRepository) Find(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.AutoWithdrawConfig, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	cfg, err := scanAutoWithdrawConfig(executor.QueryRow(ctx, queryAutoWithdrawFind, tenantID, tenantUserID))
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
	))
}
