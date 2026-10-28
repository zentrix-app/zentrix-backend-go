package repository

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"gorm.io/gorm"
)

var (
	ErrTenantNotFound     = errors.New("tenant not found")
	ErrTenantUserNotFound = errors.New("tenant user not found")
	// ErrDuplicate is returned when a concurrent first login created the same row.
	ErrDuplicate = errors.New("duplicate record")
)

// SSORepository holds the lookups needed to turn a verified broker identity into a user.
type SSORepository interface {
	FindTenantByCode(ctx context.Context, code string) (*entity.Tenant, error)
	FindTenantByID(ctx context.Context, id uuid.UUID) (*entity.Tenant, error)
	FindTenantUserByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error)
	FindTenantUserByExternalUUID(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error)
	// FindUserByEmailAnyStatus ignores status so a LOCKED user is reported as locked, not missing.
	FindUserByEmailAnyStatus(ctx context.Context, email string) (*entity.User, error)
	FindUserByIDAnyStatus(ctx context.Context, id uint64) (*entity.User, error)
	// CreateMembership inserts the user (when user.ID == 0) and the tenant membership in one transaction.
	CreateMembership(ctx context.Context, user *entity.User, membership *entity.TenantUser) error
}

type ssoRepository struct {
	db *gorm.DB
}

func NewSSORepository(db *gorm.DB) SSORepository {
	return &ssoRepository{db: db}
}

func (r *ssoRepository) FindTenantByCode(ctx context.Context, code string) (*entity.Tenant, error) {
	var tenant entity.Tenant
	err := r.db.WithContext(ctx).Where("LOWER(code) = LOWER(?)", strings.TrimSpace(code)).First(&tenant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrTenantNotFound
	}
	if err != nil {
		return nil, err
	}
	return &tenant, nil
}

func (r *ssoRepository) FindTenantByID(ctx context.Context, id uuid.UUID) (*entity.Tenant, error) {
	var tenant entity.Tenant
	err := r.db.WithContext(ctx).Where("id = ?", id).First(&tenant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrTenantNotFound
	}
	if err != nil {
		return nil, err
	}
	return &tenant, nil
}

func (r *ssoRepository) FindTenantUserByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error) {
	var tu entity.TenantUser
	err := r.db.WithContext(ctx).Where("id = ?", id).First(&tu).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrTenantUserNotFound
	}
	if err != nil {
		return nil, err
	}
	return &tu, nil
}

func (r *ssoRepository) FindTenantUserByExternalUUID(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error) {
	var tu entity.TenantUser
	err := r.db.WithContext(ctx).
		Where("tenant_id = ? AND external_user_uuid = ?", tenantID, externalUUID).
		First(&tu).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrTenantUserNotFound
	}
	if err != nil {
		return nil, err
	}
	return &tu, nil
}

func (r *ssoRepository) FindUserByEmailAnyStatus(ctx context.Context, email string) (*entity.User, error) {
	var user entity.User
	err := r.db.WithContext(ctx).Where("LOWER(email) = LOWER(?)", email).First(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrUserNotFound
	}
	if err != nil {
		return nil, err
	}
	return &user, nil
}

func (r *ssoRepository) FindUserByIDAnyStatus(ctx context.Context, id uint64) (*entity.User, error) {
	var user entity.User
	err := r.db.WithContext(ctx).Where("id = ?", id).First(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrUserNotFound
	}
	if err != nil {
		return nil, err
	}
	return &user, nil
}

func (r *ssoRepository) CreateMembership(ctx context.Context, user *entity.User, membership *entity.TenantUser) error {
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if user.ID == 0 {
			if err := tx.Create(user).Error; err != nil {
				return err
			}
		}
		membership.UserID = user.ID
		return tx.Create(membership).Error
	})
	if isUniqueViolation(err) {
		return ErrDuplicate
	}
	return err
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
