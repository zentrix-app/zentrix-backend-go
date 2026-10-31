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

// ErrUserNotFound is returned when no user matches the query.
var (
	ErrUserNotFound  = errors.New("user not found")
	ErrAdminNotFound = errors.New("admin not found")
)

// UserRepository defines persistence operations for User.
type UserRepository interface {
	FindByEmail(ctx context.Context, email string) (*entity.User, error)
	FindByID(ctx context.Context, id uint64) (*entity.User, error)
	Create(ctx context.Context, user *entity.User) error
	Update(ctx context.Context, user *entity.User) error
}

type userRepository struct {
	db database.DBTX
}

// NewUserRepository creates a pgx-backed UserRepository.
func NewUserRepository(db database.DBTX) UserRepository {
	return &userRepository{db: db}
}

func (r *userRepository) FindByEmail(ctx context.Context, email string) (*entity.User, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, name, email, email_verified, status, last_login_at, created_at, updated_at
		FROM users
		WHERE LOWER(email) = LOWER($1) AND status = 'ACTIVE'
		LIMIT 1
	`
	var user entity.User
	err := executor.QueryRow(ctx, query, strings.TrimSpace(email)).Scan(
		&user.ID,
		&user.Name,
		&user.Email,
		&user.EmailVerified,
		&user.Status,
		&user.LastLoginAt,
		&user.CreatedAt,
		&user.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

func (r *userRepository) FindByID(ctx context.Context, id uint64) (*entity.User, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, name, email, email_verified, status, last_login_at, created_at, updated_at
		FROM users
		WHERE id = $1 AND status = 'ACTIVE'
		LIMIT 1
	`
	var user entity.User
	err := executor.QueryRow(ctx, query, id).Scan(
		&user.ID,
		&user.Name,
		&user.Email,
		&user.EmailVerified,
		&user.Status,
		&user.LastLoginAt,
		&user.CreatedAt,
		&user.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

func (r *userRepository) Create(ctx context.Context, user *entity.User) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	now := time.Now().UTC()
	if user.CreatedAt.IsZero() {
		user.CreatedAt = now
	}
	user.UpdatedAt = now
	const query = `
		INSERT INTO users (name, email, email_verified, status, last_login_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, created_at, updated_at
	`
	return executor.QueryRow(ctx, query,
		user.Name,
		user.Email,
		user.EmailVerified,
		user.Status,
		user.LastLoginAt,
		user.CreatedAt,
		user.UpdatedAt,
	).Scan(&user.ID, &user.CreatedAt, &user.UpdatedAt)
}

func (r *userRepository) Update(ctx context.Context, user *entity.User) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	user.UpdatedAt = time.Now().UTC()
	const query = `
		UPDATE users
		SET name = $1, email = $2, email_verified = $3, status = $4, last_login_at = $5, updated_at = $6
		WHERE id = $7
	`
	cmd, err := executor.Exec(ctx, query,
		user.Name,
		user.Email,
		user.EmailVerified,
		user.Status,
		user.LastLoginAt,
		user.UpdatedAt,
		user.ID,
	)
	if err != nil {
		return err
	}
	if cmd.RowsAffected() == 0 {
		return ErrUserNotFound
	}
	return nil
}

// AdminRepository defines persistence operations for Admin operators.
type AdminRepository interface {
	FindByEmail(ctx context.Context, email string) (*entity.Admin, error)
	FindByID(ctx context.Context, id uuid.UUID) (*entity.Admin, error)
	Create(ctx context.Context, admin *entity.Admin) error
	Update(ctx context.Context, admin *entity.Admin) error
}

type adminRepository struct {
	db database.DBTX
}

func NewAdminRepository(db database.DBTX) AdminRepository {
	return &adminRepository{db: db}
}

func (r *adminRepository) FindByEmail(ctx context.Context, email string) (*entity.Admin, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, email, password_hash, totp_secret_enc, role, status, last_login_at, created_at, updated_at
		FROM admins
		WHERE LOWER(email) = LOWER($1) AND status = 'ACTIVE'
		LIMIT 1
	`
	var admin entity.Admin
	err := executor.QueryRow(ctx, query, strings.TrimSpace(email)).Scan(
		&admin.ID,
		&admin.Email,
		&admin.PasswordHash,
		&admin.TotpSecretEnc,
		&admin.Role,
		&admin.Status,
		&admin.LastLoginAt,
		&admin.CreatedAt,
		&admin.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAdminNotFound
		}
		return nil, err
	}
	return &admin, nil
}

func (r *adminRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.Admin, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	const query = `
		SELECT id, email, password_hash, totp_secret_enc, role, status, last_login_at, created_at, updated_at
		FROM admins
		WHERE id = $1 AND status = 'ACTIVE'
		LIMIT 1
	`
	var admin entity.Admin
	err := executor.QueryRow(ctx, query, id).Scan(
		&admin.ID,
		&admin.Email,
		&admin.PasswordHash,
		&admin.TotpSecretEnc,
		&admin.Role,
		&admin.Status,
		&admin.LastLoginAt,
		&admin.CreatedAt,
		&admin.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAdminNotFound
		}
		return nil, err
	}
	return &admin, nil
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
	const query = `
		INSERT INTO admins (id, email, password_hash, totp_secret_enc, role, status, last_login_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING created_at, updated_at
	`
	return executor.QueryRow(ctx, query,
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
}

func (r *adminRepository) Update(ctx context.Context, admin *entity.Admin) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	admin.UpdatedAt = time.Now().UTC()
	const query = `
		UPDATE admins
		SET email = $1, password_hash = $2, totp_secret_enc = $3, role = $4, status = $5, last_login_at = $6, updated_at = $7
		WHERE id = $8
	`
	cmd, err := executor.Exec(ctx, query,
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
		return err
	}
	if cmd.RowsAffected() == 0 {
		return ErrAdminNotFound
	}
	return nil
}
