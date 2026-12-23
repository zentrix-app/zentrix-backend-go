package repository

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
)

const (
	queryAdminFindByEmail = `
		SELECT id, email, password_hash, totp_secret_enc, role, status, last_login_at, created_at, updated_at, sessions_revoked_at
		FROM admins
		WHERE LOWER(email) = LOWER($1) AND status = 'ACTIVE'
		LIMIT 1
	`
	queryAdminFindByID = `
		SELECT id, email, password_hash, totp_secret_enc, role, status, last_login_at, created_at, updated_at, sessions_revoked_at
		FROM admins
		WHERE id = $1 AND status = 'ACTIVE'
		LIMIT 1
	`
	queryAdminCreate = `
		INSERT INTO admins (id, email, password_hash, totp_secret_enc, role, status, last_login_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING created_at, updated_at
	`
	// The guards make a login or refresh lose against a reset, password change or disable that committed first.
	queryAdminTouchLogin = `
		UPDATE admins SET last_login_at = $4, updated_at = $4
		WHERE id = $1 AND status = 'ACTIVE' AND password_hash = $2 AND sessions_revoked_at IS NOT DISTINCT FROM $3
	`
	// FOR SHARE waits for a running reset or disable, then sees its result.
	queryAdminConfirm = `
		SELECT 1 FROM admins
		WHERE id = $1 AND status = 'ACTIVE' AND password_hash = $2 AND sessions_revoked_at IS NOT DISTINCT FROM $3 FOR SHARE
	`
	queryAdminUpdate = `
		UPDATE admins
		SET email = $1, password_hash = $2, totp_secret_enc = $3, role = $4, status = $5, last_login_at = $6, updated_at = $7
		WHERE id = $8
	`
)

// AdminRepository defines persistence operations for Admin operators.
type AdminRepository interface {
	FindByEmail(ctx context.Context, email string) (*entity.Admin, error)
	FindByID(ctx context.Context, id uuid.UUID) (*entity.Admin, error)
	Create(ctx context.Context, admin *entity.Admin) error
	Update(ctx context.Context, admin *entity.Admin) error
	// TouchLogin records a login, or returns ErrAdminNotFound when admin's credentials, status or sessions changed since it was read.
	TouchLogin(ctx context.Context, admin *entity.Admin, at time.Time) error
	// ConfirmActive makes the same check as TouchLogin without writing.
	ConfirmActive(ctx context.Context, admin *entity.Admin) error
}

type adminRepository struct {
	db database.DBTX
}

// NewAdminRepository creates a pgx-backed AdminRepository.
func NewAdminRepository(db database.DBTX) AdminRepository {
	return &adminRepository{db: db}
}

func (r *adminRepository) FindByEmail(ctx context.Context, email string) (*entity.Admin, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	row := executor.QueryRow(ctx, queryAdminFindByEmail, strings.TrimSpace(email))
	admin, err := scanAdmin(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAdminNotFound
		}
		return nil, err
	}
	return admin, nil
}

func (r *adminRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.Admin, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	row := executor.QueryRow(ctx, queryAdminFindByID, id)
	admin, err := scanAdmin(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAdminNotFound
		}
		return nil, err
	}
	return admin, nil
}

func (r *adminRepository) Create(ctx context.Context, admin *entity.Admin) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if admin.ID == uuid.Nil {
		admin.ID = uuid.New()
	}
	now := time.Now().UTC()
	if admin.CreatedAt.IsZero() {
		admin.CreatedAt = now
	}
	admin.UpdatedAt = now
	err := executor.QueryRow(ctx, queryAdminCreate,
		admin.ID,
		admin.Email,
		admin.PasswordHash,
		admin.TotpSecretEnc,
		admin.Role,
		admin.Status,
		admin.LastLoginAt,
		admin.CreatedAt,
		admin.UpdatedAt,
	).Scan(&admin.CreatedAt, &admin.UpdatedAt)
	if err != nil {
		if database.IsUniqueViolation(err) {
			return ErrDuplicate
		}
		return err
	}
	return nil
}

func (r *adminRepository) TouchLogin(ctx context.Context, admin *entity.Admin, at time.Time) error {
	cmd, err := database.ResolveExecutor(ctx, r.db, nil).Exec(ctx, queryAdminTouchLogin, admin.ID, admin.PasswordHash, admin.SessionsRevokedAt, at)
	if err != nil {
		return err
	}
	if cmd.RowsAffected() == 0 {
		return ErrAdminNotFound
	}
	return nil
}

func (r *adminRepository) ConfirmActive(ctx context.Context, admin *entity.Admin) error {
	var one int
	err := database.ResolveExecutor(ctx, r.db, nil).QueryRow(ctx, queryAdminConfirm, admin.ID, admin.PasswordHash, admin.SessionsRevokedAt).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrAdminNotFound
	}
	return err
}

func (r *adminRepository) Update(ctx context.Context, admin *entity.Admin) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	admin.UpdatedAt = time.Now().UTC()
	cmd, err := executor.Exec(ctx, queryAdminUpdate,
		admin.Email,
		admin.PasswordHash,
		admin.TotpSecretEnc,
		admin.Role,
		admin.Status,
		admin.LastLoginAt,
		admin.UpdatedAt,
		admin.ID,
	)
	if err != nil {
		if database.IsUniqueViolation(err) {
			return ErrDuplicate
		}
		return err
	}
	if cmd.RowsAffected() == 0 {
		return ErrAdminNotFound
	}
	return nil
}
