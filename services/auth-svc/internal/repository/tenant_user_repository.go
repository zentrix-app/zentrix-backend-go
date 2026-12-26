package repository

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
)

const (
	queryTenantUserFindByID = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, tree_path, status, created_at, updated_at, COALESCE(contact_email, '')
		FROM tenant_users
		WHERE id = $1
	`
	queryTenantUserFindByExternalUUID = `
		SELECT id, tenant_id, user_id, external_user_uuid, role, tree_path, status, created_at, updated_at, COALESCE(contact_email, '')
		FROM tenant_users
		WHERE tenant_id = $1 AND external_user_uuid = $2
	`
	// A member may only see the code they typed. Once an admin moved them or replaced their F0, the parent's code is
	// another one, and a tree_history row exists.
	queryTenantUserFindProfileByID = `
		SELECT 
			tu.id, tu.tenant_id, tu.user_id, tu.external_user_uuid, tu.role,
			COALESCE(tu.display_name, ''),
			tu.referral_code, tu.parent_tenant_user_id, tu.linked_at,
			CASE WHEN NOT EXISTS (SELECT 1 FROM tree_history h WHERE h.tenant_user_id = tu.id) THEN p.referral_code END AS parent_referral_code
		FROM tenant_users tu
		LEFT JOIN tenant_users p ON tu.parent_tenant_user_id = p.id
		WHERE tu.id = $1
	`
	queryTenantUserCreate = `
		INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role, tree_path, status, created_at, updated_at, display_name, contact_email)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NULLIF($10, ''), NULLIF($11, ''))
		RETURNING created_at, updated_at
	`
	queryTenantUserSetDisplayName = `
		UPDATE tenant_users SET display_name = $2, updated_at = NOW()
		WHERE id = $1 AND display_name IS DISTINCT FROM $2
	`
	queryTenantUserLockContactEmail = `SELECT COALESCE(tu.contact_email, ''), u.email FROM tenant_users tu JOIN users u ON u.id = tu.user_id WHERE tu.id = $1 FOR NO KEY UPDATE OF tu`
	queryTenantUserSetContactEmail  = `UPDATE tenant_users SET contact_email = $2, updated_at = NOW() WHERE id = $1`
)

// TenantUserRepository defines persistence operations for TenantUser memberships.
type TenantUserRepository interface {
	FindByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error)
	FindByExternalUUID(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error)
	FindProfileByID(ctx context.Context, id uuid.UUID) (*entity.TenantUserProfile, error)
	// SetDisplayName stores the name this tenant's provider gave the member.
	SetDisplayName(ctx context.Context, id uuid.UUID, name string) error
	// SetContactEmail stores the verified email the tenant's provider reports. When it differs from the address in use,
	// the stored contact email or else users.email, it queues notice(previous) in the same transaction. It returns ErrTenantChanged like CreateMembership.
	SetContactEmail(ctx context.Context, tenant *entity.Tenant, id uuid.UUID, email string, notice func(previous string) contracts.MemberNotice) error
	// CreateMembership inserts the user (when user.ID == 0) and the membership in one transaction, or returns
	// ErrTenantChanged when tenant no longer has the SSO settings the identity was verified with.
	CreateMembership(ctx context.Context, tenant *entity.Tenant, user *entity.User, membership *entity.TenantUser) error
}

// notificationOutbox is the notice queue wallet-svc's worker publishes; auth-svc has no event bus of its own.
const notificationOutbox = contracts.ServiceWallet + "-notifications"

type tenantUserRepository struct {
	pool   *pgxpool.Pool
	outbox database.OutboxRepository
}

// NewTenantUserRepository creates a pgx-backed TenantUserRepository.
func NewTenantUserRepository(pool *pgxpool.Pool) TenantUserRepository {
	return &tenantUserRepository{pool: pool, outbox: database.NewOutboxRepository(pool)}
}

func (r *tenantUserRepository) find(ctx context.Context, query string, args ...any) (*entity.TenantUser, error) {
	tu, err := scanTenantUser(database.ResolveExecutor(ctx, r.pool, nil).QueryRow(ctx, query, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTenantUserNotFound
	}
	return tu, err
}

func (r *tenantUserRepository) FindByID(ctx context.Context, id uuid.UUID) (*entity.TenantUser, error) {
	return r.find(ctx, queryTenantUserFindByID, id)
}

func (r *tenantUserRepository) FindByExternalUUID(ctx context.Context, tenantID uuid.UUID, externalUUID string) (*entity.TenantUser, error) {
	return r.find(ctx, queryTenantUserFindByExternalUUID, tenantID, externalUUID)
}

func (r *tenantUserRepository) FindProfileByID(ctx context.Context, id uuid.UUID) (*entity.TenantUserProfile, error) {
	row := database.ResolveExecutor(ctx, r.pool, nil).QueryRow(ctx, queryTenantUserFindProfileByID, id)
	var p entity.TenantUserProfile
	if err := row.Scan(
		&p.ID,
		&p.TenantID,
		&p.UserID,
		&p.ExternalUserUUID,
		&p.Role,
		&p.DisplayName,
		&p.ReferralCode,
		&p.ParentTenantUserID,
		&p.LinkedAt,
		&p.ParentReferralCode,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantUserNotFound
		}
		return nil, err
	}
	return &p, nil
}

func (r *tenantUserRepository) SetDisplayName(ctx context.Context, id uuid.UUID, name string) error {
	_, err := database.ResolveExecutor(ctx, r.pool, nil).Exec(ctx, queryTenantUserSetDisplayName, id, name)
	return err
}

func (r *tenantUserRepository) SetContactEmail(ctx context.Context, tenant *entity.Tenant, id uuid.UUID, email string, notice func(previous string) contracts.MemberNotice) error {
	return database.WithinTransaction(ctx, r.pool, func(ctx context.Context) error {
		tx := database.ResolveExecutor(ctx, r.pool, nil)
		if err := confirmTenant(ctx, tx, tenant); err != nil {
			return err
		}
		// The row lock makes concurrent logins see each other's value, so one change sends one notice.
		var contact, previous string
		if err := tx.QueryRow(ctx, queryTenantUserLockContactEmail, id).Scan(&contact, &previous); err != nil {
			return err
		}
		if strings.EqualFold(contact, email) {
			return nil
		}
		if contact != "" {
			previous = contact
		}
		if _, err := tx.Exec(ctx, queryTenantUserSetContactEmail, id, email); err != nil {
			return err
		}
		if strings.EqualFold(previous, email) {
			return nil
		}
		now := time.Now()
		payload, err := json.Marshal(notice(previous).Event(now))
		if err != nil {
			return err
		}
		return r.outbox.Save(ctx, tx, &database.OutboxMessage{Service: notificationOutbox, Topic: contracts.TopicNotificationEvents,
			Key: id.String(), Payload: payload, CreatedAt: now.UTC()})
	})
}

func (r *tenantUserRepository) CreateMembership(ctx context.Context, tenant *entity.Tenant, user *entity.User, membership *entity.TenantUser) error {
	err := database.WithinTransaction(ctx, r.pool, func(txCtx context.Context) error {
		tx := database.ResolveExecutor(txCtx, r.pool, nil)
		if err := confirmTenant(txCtx, tx, tenant); err != nil {
			return err
		}
		if user.ID == 0 {
			now := time.Now().UTC()
			if user.CreatedAt.IsZero() {
				user.CreatedAt = now
			}
			user.UpdatedAt = now
			if err := tx.QueryRow(txCtx, queryUserCreate,
				user.Name,
				user.Email,
				user.EmailVerified,
				user.Status,
				user.LastLoginAt,
				user.CreatedAt,
				user.UpdatedAt,
			).Scan(&user.ID, &user.CreatedAt, &user.UpdatedAt); err != nil {
				return err
			}
		}

		membership.UserID = user.ID
		if membership.ID == uuid.Nil {
			membership.ID = uuid.New()
		}
		now := time.Now().UTC()
		if membership.CreatedAt.IsZero() {
			membership.CreatedAt = now
		}
		membership.UpdatedAt = now
		return tx.QueryRow(txCtx, queryTenantUserCreate,
			membership.ID,
			membership.TenantID,
			membership.UserID,
			membership.ExternalUserUUID,
			membership.Role,
			membership.TreePath,
			membership.Status,
			membership.CreatedAt,
			membership.UpdatedAt,
			membership.DisplayName,
			membership.ContactEmail,
		).Scan(&membership.CreatedAt, &membership.UpdatedAt)
	})
	if database.IsUniqueViolation(err) {
		return ErrDuplicate
	}
	return err
}
