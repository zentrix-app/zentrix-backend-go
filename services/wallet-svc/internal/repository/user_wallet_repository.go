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

type UserWalletRepository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*entity.UserWallet, error)
	FindByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID) ([]*entity.UserWallet, error)
	FindActiveDefault(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.UserWallet, error)
	FindByAddress(ctx context.Context, tenantID, tenantUserID uuid.UUID, address string) (*entity.UserWallet, error)
	Create(ctx context.Context, w *entity.UserWallet) error
	Update(ctx context.Context, w *entity.UserWallet) error
	ClearDefaults(ctx context.Context, tenantID, tenantUserID, exceptWalletID uuid.UUID) error
}

type WalletOtpRepository interface {
	FindLatestActive(ctx context.Context, userWalletID uuid.UUID) (*entity.WalletOtp, error)
	Create(ctx context.Context, otp *entity.WalletOtp) error
	Update(ctx context.Context, otp *entity.WalletOtp) error
}

type userWalletRepository struct {
	db database.DBTX
}

func NewUserWalletRepository(db database.DBTX) UserWalletRepository {
	return &userWalletRepository{db: db}
}

func (r *userWalletRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.UserWallet, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, tenant_user_id, network, wallet_address, status,
		       verified_at, is_default, created_at, updated_at
		FROM user_wallets
		WHERE id = $1
		LIMIT 1
	`
	var w entity.UserWallet
	err := executor.QueryRow(ctx, query, id).Scan(
		&w.ID,
		&w.TenantID,
		&w.TenantUserID,
		&w.Network,
		&w.WalletAddress,
		&w.Status,
		&w.VerifiedAt,
		&w.IsDefault,
		&w.CreatedAt,
		&w.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func (r *userWalletRepository) FindByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID) ([]*entity.UserWallet, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, tenant_user_id, network, wallet_address, status,
		       verified_at, is_default, created_at, updated_at
		FROM user_wallets
		WHERE tenant_id = $1 AND tenant_user_id = $2
		ORDER BY created_at DESC
	`
	rows, err := executor.Query(ctx, query, tenantID, tenantUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var wallets []*entity.UserWallet
	for rows.Next() {
		var w entity.UserWallet
		if err := rows.Scan(
			&w.ID,
			&w.TenantID,
			&w.TenantUserID,
			&w.Network,
			&w.WalletAddress,
			&w.Status,
			&w.VerifiedAt,
			&w.IsDefault,
			&w.CreatedAt,
			&w.UpdatedAt,
		); err != nil {
			return nil, err
		}
		wallets = append(wallets, &w)
	}
	return wallets, rows.Err()
}

func (r *userWalletRepository) FindActiveDefault(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.UserWallet, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const queryDefault = `
		SELECT id, tenant_id, tenant_user_id, network, wallet_address, status,
		       verified_at, is_default, created_at, updated_at
		FROM user_wallets
		WHERE tenant_id = $1 AND tenant_user_id = $2 AND status = 'ACTIVE' AND is_default = true
		ORDER BY updated_at DESC
		LIMIT 1
	`
	var w entity.UserWallet
	err := executor.QueryRow(ctx, queryDefault, tenantID, tenantUserID).Scan(
		&w.ID,
		&w.TenantID,
		&w.TenantUserID,
		&w.Network,
		&w.WalletAddress,
		&w.Status,
		&w.VerifiedAt,
		&w.IsDefault,
		&w.CreatedAt,
		&w.UpdatedAt,
	)
	if err == nil {
		return &w, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}

	const queryActive = `
		SELECT id, tenant_id, tenant_user_id, network, wallet_address, status,
		       verified_at, is_default, created_at, updated_at
		FROM user_wallets
		WHERE tenant_id = $1 AND tenant_user_id = $2 AND status = 'ACTIVE'
		ORDER BY updated_at DESC
		LIMIT 1
	`
	err = executor.QueryRow(ctx, queryActive, tenantID, tenantUserID).Scan(
		&w.ID,
		&w.TenantID,
		&w.TenantUserID,
		&w.Network,
		&w.WalletAddress,
		&w.Status,
		&w.VerifiedAt,
		&w.IsDefault,
		&w.CreatedAt,
		&w.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func (r *userWalletRepository) FindByAddress(ctx context.Context, tenantID, tenantUserID uuid.UUID, address string) (*entity.UserWallet, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, tenant_id, tenant_user_id, network, wallet_address, status,
		       verified_at, is_default, created_at, updated_at
		FROM user_wallets
		WHERE tenant_id = $1 AND tenant_user_id = $2 AND LOWER(wallet_address) = LOWER($3)
		LIMIT 1
	`
	var w entity.UserWallet
	err := executor.QueryRow(ctx, query, tenantID, tenantUserID, strings.TrimSpace(address)).Scan(
		&w.ID,
		&w.TenantID,
		&w.TenantUserID,
		&w.Network,
		&w.WalletAddress,
		&w.Status,
		&w.VerifiedAt,
		&w.IsDefault,
		&w.CreatedAt,
		&w.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func (r *userWalletRepository) Create(ctx context.Context, w *entity.UserWallet) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if w.ID == uuid.Nil {
		w.ID = uuid.New()
	}
	now := time.Now().UTC()
	if w.CreatedAt.IsZero() {
		w.CreatedAt = now
	}
	w.UpdatedAt = now

	const query = `
		INSERT INTO user_wallets (
			id, tenant_id, tenant_user_id, network, wallet_address, status,
			verified_at, is_default, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING created_at, updated_at
	`
	return executor.QueryRow(ctx, query,
		w.ID,
		w.TenantID,
		w.TenantUserID,
		w.Network,
		w.WalletAddress,
		w.Status,
		w.VerifiedAt,
		w.IsDefault,
		w.CreatedAt,
		w.UpdatedAt,
	).Scan(&w.CreatedAt, &w.UpdatedAt)
}

func (r *userWalletRepository) Update(ctx context.Context, w *entity.UserWallet) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	w.UpdatedAt = time.Now().UTC()
	const query = `
		UPDATE user_wallets
		SET tenant_id = $1, tenant_user_id = $2, network = $3, wallet_address = $4,
		    status = $5, verified_at = $6, is_default = $7, updated_at = $8
		WHERE id = $9
	`
	_, err := executor.Exec(ctx, query,
		w.TenantID,
		w.TenantUserID,
		w.Network,
		w.WalletAddress,
		w.Status,
		w.VerifiedAt,
		w.IsDefault,
		w.UpdatedAt,
		w.ID,
	)
	return err
}

func (r *userWalletRepository) ClearDefaults(ctx context.Context, tenantID, tenantUserID, exceptWalletID uuid.UUID) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	now := time.Now().UTC()
	const query = `
		UPDATE user_wallets
		SET is_default = false, status = 'DISABLED', updated_at = $1
		WHERE tenant_id = $2 AND tenant_user_id = $3 AND id != $4 AND (is_default = true OR status = 'ACTIVE')
	`
	_, err := executor.Exec(ctx, query, now, tenantID, tenantUserID, exceptWalletID)
	return err
}

// --- WalletOtpRepository ---

type walletOtpRepository struct {
	db database.DBTX
}

func NewWalletOtpRepository(db database.DBTX) WalletOtpRepository {
	return &walletOtpRepository{db: db}
}

func (r *walletOtpRepository) FindLatestActive(ctx context.Context, userWalletID uuid.UUID) (*entity.WalletOtp, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, user_wallet_id, otp_hash, expires_at, failed_attempts, used_at, created_at
		FROM wallet_otps
		WHERE user_wallet_id = $1 AND used_at IS NULL
		ORDER BY created_at DESC
		LIMIT 1
	`
	var o entity.WalletOtp
	err := executor.QueryRow(ctx, query, userWalletID).Scan(
		&o.ID,
		&o.UserWalletID,
		&o.OtpHash,
		&o.ExpiresAt,
		&o.FailedAttempts,
		&o.UsedAt,
		&o.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &o, nil
}

func (r *walletOtpRepository) Create(ctx context.Context, otp *entity.WalletOtp) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if otp.ID == uuid.Nil {
		otp.ID = uuid.New()
	}
	if otp.CreatedAt.IsZero() {
		otp.CreatedAt = time.Now().UTC()
	}

	const query = `
		INSERT INTO wallet_otps (id, user_wallet_id, otp_hash, expires_at, failed_attempts, used_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING created_at
	`
	return executor.QueryRow(ctx, query,
		otp.ID,
		otp.UserWalletID,
		otp.OtpHash,
		otp.ExpiresAt,
		otp.FailedAttempts,
		otp.UsedAt,
		otp.CreatedAt,
	).Scan(&otp.CreatedAt)
}

func (r *walletOtpRepository) Update(ctx context.Context, otp *entity.WalletOtp) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		UPDATE wallet_otps
		SET user_wallet_id = $1, otp_hash = $2, expires_at = $3, failed_attempts = $4, used_at = $5
		WHERE id = $6
	`
	_, err := executor.Exec(ctx, query,
		otp.UserWalletID,
		otp.OtpHash,
		otp.ExpiresAt,
		otp.FailedAttempts,
		otp.UsedAt,
		otp.ID,
	)
	return err
}
