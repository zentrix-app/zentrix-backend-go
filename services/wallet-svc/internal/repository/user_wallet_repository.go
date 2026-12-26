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
	userWalletColumns = `id, tenant_id, tenant_user_id, network, wallet_address, status,
		       verified_at, is_default, created_at, updated_at, usable_at`

	queryUserWalletFindByID = `
		SELECT ` + userWalletColumns + `
		FROM user_wallets
		WHERE id = $1
		LIMIT 1
	`

	queryUserWalletFindByTenantUser = `
		SELECT ` + userWalletColumns + `
		FROM user_wallets
		WHERE tenant_id = $1 AND tenant_user_id = $2
		ORDER BY created_at DESC
	`

	queryUserWalletFindActiveDefault = `
		SELECT ` + userWalletColumns + `
		FROM user_wallets
		WHERE tenant_id = $1 AND tenant_user_id = $2 AND status = '` + entity.UserWalletStatusActive + `' AND is_default = true
		ORDER BY updated_at DESC
		LIMIT 1
	`

	queryUserWalletFindActive = `
		SELECT ` + userWalletColumns + `
		FROM user_wallets
		WHERE tenant_id = $1 AND tenant_user_id = $2 AND status = '` + entity.UserWalletStatusActive + `'
		ORDER BY updated_at DESC
		LIMIT 1
	`

	queryUserWalletFindByAddress = `
		SELECT ` + userWalletColumns + `
		FROM user_wallets
		WHERE tenant_id = $1 AND tenant_user_id = $2 AND LOWER(wallet_address) = LOWER($3)
		LIMIT 1
	`

	queryUserWalletCreate = `
		INSERT INTO user_wallets (` + userWalletColumns + `)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		RETURNING ` + userWalletColumns + `
	`

	queryUserWalletUpdate = `
		UPDATE user_wallets
		SET tenant_id = $1, tenant_user_id = $2, network = $3, wallet_address = $4,
		    status = $5, verified_at = $6, is_default = $7, updated_at = $8, usable_at = $10
		WHERE id = $9
		RETURNING ` + userWalletColumns + `
	`

	queryUserWalletClearDefaults = `
		UPDATE user_wallets
		SET is_default = false, updated_at = $1
		WHERE tenant_id = $2 AND tenant_user_id = $3 AND id != $4 AND is_default = true
	`

	queryUserWalletOtherVerified = `
		SELECT EXISTS (
			SELECT 1 FROM user_wallets
			WHERE tenant_id = $1 AND tenant_user_id = $2 AND id <> $3
			  AND (verified_at IS NOT NULL OR status = '` + entity.UserWalletStatusActive + `')
		)
	`

	queryUserWalletInFlight = `
		SELECT EXISTS (SELECT 1 FROM withdrawals WHERE user_wallet_id = $1 AND status = ANY($2))
	`

	queryUserWalletDisableAutoWithdraw = `
		UPDATE auto_withdraw_configs
		SET enabled = FALSE, user_wallet_id = NULL, updated_at = $4
		WHERE tenant_id = $1 AND tenant_user_id = $2 AND user_wallet_id = $3
	`

	queryUserWalletPromoteNewest = `
		UPDATE user_wallets
		SET is_default = TRUE, updated_at = $3
		WHERE id = (
			SELECT id FROM user_wallets
			WHERE tenant_id = $1 AND tenant_user_id = $2 AND status = '` + entity.UserWalletStatusActive + `'
			ORDER BY verified_at DESC NULLS LAST, created_at DESC
			LIMIT 1
		) AND NOT EXISTS (
			SELECT 1 FROM user_wallets
			WHERE tenant_id = $1 AND tenant_user_id = $2 AND status = '` + entity.UserWalletStatusActive + `' AND is_default
		)
	`

	// NO KEY UPDATE serializes callers without blocking FK inserts that reference tenant_users.
	queryUserWalletLockByTenantUser = `
		SELECT 1 FROM tenant_users WHERE id = $2 AND tenant_id = $1 FOR NO KEY UPDATE
	`

	queryWalletOtpFindLatestActive = `
		SELECT id, user_wallet_id, otp_hash, expires_at, failed_attempts, used_at, created_at
		FROM wallet_otps
		WHERE user_wallet_id = $1 AND used_at IS NULL
		ORDER BY created_at DESC
		LIMIT 1
	`

	queryWalletOtpUsageSince = `
		SELECT COUNT(*), COALESCE(SUM(o.failed_attempts), 0), MAX(o.created_at)
		FROM wallet_otps o JOIN user_wallets w ON w.id = o.user_wallet_id
		WHERE w.tenant_id = $1 AND w.tenant_user_id = $2 AND o.created_at > $3
	`

	queryWalletOtpCreate = `
		INSERT INTO wallet_otps (id, user_wallet_id, otp_hash, expires_at, failed_attempts, used_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING created_at
	`

	queryWalletOtpUpdate = `
		UPDATE wallet_otps
		SET user_wallet_id = $1, otp_hash = $2, expires_at = $3, failed_attempts = $4, used_at = $5
		WHERE id = $6
	`
)

func scanUserWallet(s rowScanner) (*entity.UserWallet, error) {
	var w entity.UserWallet
	if err := s.Scan(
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
		&w.UsableAt,
	); err != nil {
		return nil, err
	}
	return &w, nil
}

type UserWalletRepository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*entity.UserWallet, error)
	FindByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID) ([]*entity.UserWallet, error)
	FindActiveDefault(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.UserWallet, error)
	FindByAddress(ctx context.Context, tenantID, tenantUserID uuid.UUID, address string) (*entity.UserWallet, error)
	Create(ctx context.Context, w *entity.UserWallet) error
	Update(ctx context.Context, w *entity.UserWallet) error
	ClearDefaults(ctx context.Context, tenantID, tenantUserID, exceptWalletID uuid.UUID) error
	// HasOtherVerified reports whether the member ever verified an address other than this wallet's.
	HasOtherVerified(ctx context.Context, tenantID, tenantUserID, walletID uuid.UUID) (bool, error)
	// HasInFlight reports a withdrawal to the wallet that is not CONFIRMED or FAILED yet.
	HasInFlight(ctx context.Context, walletID uuid.UUID) (bool, error)
	// Remove disables the wallet and the auto-withdraw config that pays to it, and leaves the newest ACTIVE wallet as
	// default; call it under LockByTenantUser.
	Remove(ctx context.Context, w *entity.UserWallet) error
	// LockByTenantUser serializes payout-wallet changes of one user; call inside a transaction before reading.
	LockByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID) error
}

// OtpUsage sums up one member's codes over every address.
type OtpUsage struct {
	Codes          int
	FailedAttempts int
	LastSentAt     *time.Time
}

type WalletOtpRepository interface {
	// UsageSince counts codes created after since; call it under LockByTenantUser.
	UsageSince(ctx context.Context, tenantID, tenantUserID uuid.UUID, since time.Time) (OtpUsage, error)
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
	w, err := scanUserWallet(executor.QueryRow(ctx, queryUserWalletFindByID, id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrWalletNotFound
		}
		return nil, err
	}
	return w, nil
}

func (r *userWalletRepository) FindByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID) ([]*entity.UserWallet, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	rows, err := executor.Query(ctx, queryUserWalletFindByTenantUser, tenantID, tenantUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var wallets []*entity.UserWallet
	for rows.Next() {
		w, err := scanUserWallet(rows)
		if err != nil {
			return nil, err
		}
		wallets = append(wallets, w)
	}
	return wallets, rows.Err()
}

func (r *userWalletRepository) FindActiveDefault(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.UserWallet, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	w, err := scanUserWallet(executor.QueryRow(ctx, queryUserWalletFindActiveDefault, tenantID, tenantUserID))
	if err == nil {
		return w, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}

	w, err = scanUserWallet(executor.QueryRow(ctx, queryUserWalletFindActive, tenantID, tenantUserID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrWalletNotFound
		}
		return nil, err
	}
	return w, nil
}

func (r *userWalletRepository) FindByAddress(ctx context.Context, tenantID, tenantUserID uuid.UUID, address string) (*entity.UserWallet, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	w, err := scanUserWallet(executor.QueryRow(ctx, queryUserWalletFindByAddress, tenantID, tenantUserID, strings.TrimSpace(address)))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return w, nil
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

	saved, err := scanUserWallet(executor.QueryRow(ctx, queryUserWalletCreate,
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
		w.UsableAt,
	))
	if err != nil {
		return err
	}
	*w = *saved
	return nil
}

func (r *userWalletRepository) Update(ctx context.Context, w *entity.UserWallet) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	w.UpdatedAt = time.Now().UTC()
	saved, err := scanUserWallet(executor.QueryRow(ctx, queryUserWalletUpdate,
		w.TenantID,
		w.TenantUserID,
		w.Network,
		w.WalletAddress,
		w.Status,
		w.VerifiedAt,
		w.IsDefault,
		w.UpdatedAt,
		w.ID,
		w.UsableAt,
	))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrWalletNotFound
		}
		return err
	}
	*w = *saved
	return nil
}

func (r *userWalletRepository) ClearDefaults(ctx context.Context, tenantID, tenantUserID, exceptWalletID uuid.UUID) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	now := time.Now().UTC()
	_, err := executor.Exec(ctx, queryUserWalletClearDefaults, now, tenantID, tenantUserID, exceptWalletID)
	return err
}

func (r *userWalletRepository) HasOtherVerified(ctx context.Context, tenantID, tenantUserID, walletID uuid.UUID) (bool, error) {
	var found bool
	err := database.ResolveExecutor(ctx, r.db, nil).QueryRow(ctx, queryUserWalletOtherVerified, tenantID, tenantUserID, walletID).Scan(&found)
	return found, err
}

func (r *userWalletRepository) HasInFlight(ctx context.Context, walletID uuid.UUID) (bool, error) {
	var found bool
	err := database.ResolveExecutor(ctx, r.db, nil).QueryRow(ctx, queryUserWalletInFlight, walletID, entity.InFlightWithdrawalStatuses).Scan(&found)
	return found, err
}

func (r *userWalletRepository) Remove(ctx context.Context, w *entity.UserWallet) error {
	w.Status, w.IsDefault = entity.UserWalletStatusDisabled, false
	if err := r.Update(ctx, w); err != nil {
		return err
	}
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if _, err := executor.Exec(ctx, queryUserWalletDisableAutoWithdraw, w.TenantID, w.TenantUserID, w.ID, w.UpdatedAt); err != nil {
		return err
	}
	_, err := executor.Exec(ctx, queryUserWalletPromoteNewest, w.TenantID, w.TenantUserID, w.UpdatedAt)
	return err
}

func (r *userWalletRepository) LockByTenantUser(ctx context.Context, tenantID, tenantUserID uuid.UUID) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	_, err := executor.Exec(ctx, queryUserWalletLockByTenantUser, tenantID, tenantUserID)
	return err
}

type walletOtpRepository struct {
	db database.DBTX
}

func NewWalletOtpRepository(db database.DBTX) WalletOtpRepository {
	return &walletOtpRepository{db: db}
}

func (r *walletOtpRepository) UsageSince(ctx context.Context, tenantID, tenantUserID uuid.UUID, since time.Time) (OtpUsage, error) {
	var u OtpUsage
	err := database.ResolveExecutor(ctx, r.db, nil).QueryRow(ctx, queryWalletOtpUsageSince, tenantID, tenantUserID, since).
		Scan(&u.Codes, &u.FailedAttempts, &u.LastSentAt)
	return u, err
}

func (r *walletOtpRepository) FindLatestActive(ctx context.Context, userWalletID uuid.UUID) (*entity.WalletOtp, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var o entity.WalletOtp
	err := executor.QueryRow(ctx, queryWalletOtpFindLatestActive, userWalletID).Scan(
		&o.ID,
		&o.UserWalletID,
		&o.OtpHash,
		&o.ExpiresAt,
		&o.FailedAttempts,
		&o.UsedAt,
		&o.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrOtpExpired
		}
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

	return executor.QueryRow(ctx, queryWalletOtpCreate,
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
	_, err := executor.Exec(ctx, queryWalletOtpUpdate,
		otp.UserWalletID,
		otp.OtpHash,
		otp.ExpiresAt,
		otp.FailedAttempts,
		otp.UsedAt,
		otp.ID,
	)
	return err
}
