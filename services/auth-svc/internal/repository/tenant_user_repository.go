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
	queryTenantUserFindProfileByID = `
		SELECT tu.id, tu.tenant_id, t.code, t.name, tu.user_id, tu.external_user_uuid, tu.role, COALESCE(tu.display_name, ''),
		       tu.parent_tenant_user_id, tu.linked_at
		FROM tenant_users tu
		JOIN tenants t ON t.id = tu.tenant_id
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
	// No row means another login claimed the membership first. FOR UPDATE because user_id is part of a unique key.
	queryTenantUserLockUnclaimed = `
		SELECT TRUE FROM tenant_users tu JOIN users u ON u.id = tu.user_id
		WHERE tu.id = $1 AND u.id = $2 AND u.email LIKE '%' || $3
		FOR UPDATE
	`
	queryUserReplacePlaceholder = `
		UPDATE users SET name = COALESCE(NULLIF($2, ''), name), email = $3, email_verified = $4, last_login_at = $5, updated_at = NOW()
		WHERE id = $1
		RETURNING name, created_at, updated_at
	`
	// queryTenantUserBindAccounts gives a member the accounts the broker reported before he had a membership. Without it they
	// wait for their next trade or statement, and he does not see what he traded so far.
	queryTenantUserBindAccounts = `
		UPDATE trading_accounts SET tenant_user_id = $1, updated_at = NOW()
		WHERE tenant_id = $2 AND external_client_id = $3 AND tenant_user_id IS NULL
	`

	queryTenantUserClaim = `
		UPDATE tenant_users
		SET user_id = $2, display_name = COALESCE(NULLIF($3, ''), display_name), contact_email = NULLIF($4, ''), updated_at = NOW()
		WHERE id = $1
	`
	queryUserDelete                = `DELETE FROM users WHERE id = $1`
	queryTenantUserSetContactEmail = `UPDATE tenant_users SET contact_email = $2, updated_at = NOW() WHERE id = $1`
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
	// ClaimMembership gives a membership still held by its placeholder user (membership.UserID) to the person who signed in,
	// with everything that hangs on it. An existing user takes it over and the placeholder is deleted; for a new one
	// (user.ID == 0) the placeholder row becomes the user. DisplayName and ContactEmail are stored when set.
	// It returns ErrDuplicate when the membership was claimed or the email taken meanwhile, or when the user already has
	// another membership in the tenant, and ErrTenantChanged like CreateMembership.
	ClaimMembership(ctx context.Context, tenant *entity.Tenant, user *entity.User, membership *entity.TenantUser) error
}

// notificationOutbox is the notice queue wallet-svc's worker publishes; auth-svc has no event bus of its own.
const notificationOutbox = contracts.ServiceWallet + "-notifications"

// QueueEmail returns a function that hands an email to notification-svc through the outbox.
func QueueEmail(pool *pgxpool.Pool) func(ctx context.Context, event contracts.NotificationEvent) error {
	outbox := database.NewOutboxRepository(pool)
	return func(ctx context.Context, event contracts.NotificationEvent) error {
		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}
		return database.WithinTransaction(ctx, pool, func(txCtx context.Context) error {
			return outbox.Save(txCtx, database.ResolveExecutor(txCtx, pool, nil), &database.OutboxMessage{Service: notificationOutbox,
				Topic: contracts.TopicNotificationEvents, Key: event.ID, Payload: payload, CreatedAt: time.Now().UTC()})
		})
	}
}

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
		&p.TenantCode,
		&p.TenantName,
		&p.UserID,
		&p.ExternalUserUUID,
		&p.Role,
		&p.DisplayName,
		&p.ParentTenantUserID,
		&p.LinkedAt,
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
		if err := tx.QueryRow(txCtx, queryTenantUserCreate,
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
		).Scan(&membership.CreatedAt, &membership.UpdatedAt); err != nil {
			return err
		}
		_, err := tx.Exec(txCtx, queryTenantUserBindAccounts, membership.ID, membership.TenantID, membership.ExternalUserUUID)
		return err
	})
	if database.IsUniqueViolation(err) {
		return ErrDuplicate
	}
	return err
}

func (r *tenantUserRepository) ClaimMembership(ctx context.Context, tenant *entity.Tenant, user *entity.User, membership *entity.TenantUser) error {
	owner := user.ID
	err := database.WithinTransaction(ctx, r.pool, func(ctx context.Context) error {
		tx := database.ResolveExecutor(ctx, r.pool, nil)
		if err := confirmTenant(ctx, tx, tenant); err != nil {
			return err
		}
		placeholder := membership.UserID
		var unclaimed bool
		err := tx.QueryRow(ctx, queryTenantUserLockUnclaimed, membership.ID, placeholder, contracts.UnclaimedEmailDomain).Scan(&unclaimed)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDuplicate
		}
		if err != nil {
			return err
		}
		if owner == 0 {
			if err := tx.QueryRow(ctx, queryUserReplacePlaceholder, placeholder, user.Name, user.Email, user.EmailVerified, user.LastLoginAt).
				Scan(&user.Name, &user.CreatedAt, &user.UpdatedAt); err != nil {
				return err
			}
			owner = placeholder
		}
		if _, err := tx.Exec(ctx, queryTenantUserClaim, membership.ID, owner, membership.DisplayName, membership.ContactEmail); err != nil {
			return err
		}
		if owner != placeholder {
			if _, err := tx.Exec(ctx, queryUserDelete, placeholder); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, queryTenantUserBindAccounts, membership.ID, membership.TenantID, membership.ExternalUserUUID)
		return err
	})
	if database.IsUniqueViolation(err) {
		return ErrDuplicate
	}
	if err != nil {
		return err
	}
	user.ID, membership.UserID = owner, owner
	return nil
}
