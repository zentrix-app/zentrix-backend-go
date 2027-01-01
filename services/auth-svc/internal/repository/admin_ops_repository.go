package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
)

// Rows are locked FOR NO KEY UPDATE (except LockMembers) so foreign key checks from other transactions never deadlock with them.
const (
	queryTenantColumns = `id, code, name, status, sso_issuer, sso_client_id, sso_client_secret_enc, created_at, updated_at, sessions_revoked_at, billing_email`

	queryAdminAccount = `
		SELECT a.id, a.email, COALESCE(a.name, ''), a.role, a.status, a.all_tenants,
		       COALESCE((SELECT array_agg(s.tenant_id ORDER BY s.tenant_id) FROM admin_tenant_scopes s WHERE s.admin_id = a.id), '{}'),
		       a.totp_secret_enc <> '', a.last_login_at
		FROM admins a`
)

// BrokerConnection is one broker_connections row; secrets stay encrypted.
type BrokerConnection struct {
	WebhookSecretEnc  *string
	StatementURL      *string
	StatementTokenEnc *string
	Enabled           bool
	UpdatedAt         time.Time
}

// AdminOpsRepository persists tenant onboarding and admin team changes.
type AdminOpsRepository struct {
	pool *pgxpool.Pool
}

func NewAdminOpsRepository(pool *pgxpool.Pool) *AdminOpsRepository {
	return &AdminOpsRepository{pool: pool}
}

func (r *AdminOpsRepository) db(ctx context.Context) database.DBTX {
	return database.ResolveExecutor(ctx, r.pool, nil)
}

// InTx runs fn in one transaction carried by the context.
func (r *AdminOpsRepository) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return database.WithinTransaction(ctx, r.pool, fn)
}

func (r *AdminOpsRepository) CreateTenant(ctx context.Context, t *entity.Tenant) error {
	err := r.db(ctx).QueryRow(ctx, `
		INSERT INTO tenants (id, code, name, status, sso_issuer, sso_client_id, sso_client_secret_enc)
		VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING created_at, updated_at`,
		t.ID, t.Code, t.Name, t.Status, t.SsoIssuer, t.SsoClientID, t.SsoClientSecretEnc).Scan(&t.CreatedAt, &t.UpdatedAt)
	if database.IsUniqueViolation(err) {
		return ErrDuplicate
	}
	return err
}

// RowLock is the locking clause of FindTenant.
type RowLock string

const (
	NoLock  RowLock = ""
	LockRow RowLock = " FOR NO KEY UPDATE"
	// LockMembers also waits for, and holds back, every insert that references the tenant, such as a new member.
	LockMembers RowLock = " FOR UPDATE"
)

func (r *AdminOpsRepository) FindTenant(ctx context.Context, id uuid.UUID, lock RowLock) (*entity.Tenant, error) {
	q := `SELECT ` + queryTenantColumns + ` FROM tenants WHERE id = $1` + string(lock)
	t, err := scanTenant(r.db(ctx).QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTenantNotFound
	}
	return t, err
}

func (r *AdminOpsRepository) UpdateTenant(ctx context.Context, t *entity.Tenant) error {
	return r.db(ctx).QueryRow(ctx, `
		UPDATE tenants SET name = $2, status = $3, sso_issuer = $4, sso_client_id = $5, sso_client_secret_enc = $6,
			sessions_revoked_at = $7, billing_email = $8, updated_at = NOW()
		WHERE id = $1 RETURNING updated_at`,
		t.ID, t.Name, t.Status, t.SsoIssuer, t.SsoClientID, t.SsoClientSecretEnc, t.SessionsRevokedAt, t.BillingEmail).Scan(&t.UpdatedAt)
}

// HasMembers is only reliable while the tenant is held with LockMembers.
func (r *AdminOpsRepository) HasMembers(ctx context.Context, tenantID uuid.UUID) (bool, error) {
	var ok bool
	err := r.db(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tenant_users WHERE tenant_id = $1)`, tenantID).Scan(&ok)
	return ok, err
}

// LockActivations serializes tenant activations and returns the tenants whose members can log in.
func (r *AdminOpsRepository) LockActivations(ctx context.Context) ([]string, error) {
	if _, err := r.db(ctx).Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('auth.tenant_activation'))`); err != nil {
		return nil, err
	}
	return activeSSOCodes(ctx, r.db(ctx))
}

// FindConnection returns nil when the tenant has no saved connection.
func (r *AdminOpsRepository) FindConnection(ctx context.Context, tenantID uuid.UUID) (*BrokerConnection, error) {
	var c BrokerConnection
	err := r.db(ctx).QueryRow(ctx, `
		SELECT webhook_secret_enc, statement_url, statement_token_enc, enabled, updated_at
		FROM broker_connections WHERE tenant_id = $1`, tenantID).
		Scan(&c.WebhookSecretEnc, &c.StatementURL, &c.StatementTokenEnc, &c.Enabled, &c.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (r *AdminOpsRepository) SaveConnection(ctx context.Context, tenantID, adminID uuid.UUID, c *BrokerConnection) error {
	return r.db(ctx).QueryRow(ctx, `
		INSERT INTO broker_connections (tenant_id, webhook_secret_enc, statement_url, statement_token_enc, enabled, updated_by)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (tenant_id) DO UPDATE SET webhook_secret_enc = EXCLUDED.webhook_secret_enc,
			statement_url = EXCLUDED.statement_url, statement_token_enc = EXCLUDED.statement_token_enc,
			enabled = EXCLUDED.enabled, updated_by = EXCLUDED.updated_by, updated_at = NOW()
		RETURNING updated_at`,
		tenantID, c.WebhookSecretEnc, c.StatementURL, c.StatementTokenEnc, c.Enabled, adminID).Scan(&c.UpdatedAt)
}

func scanAdminAccount(row rowScanner) (dto.AdminAccount, error) {
	var a dto.AdminAccount
	err := row.Scan(&a.ID, &a.Email, &a.Name, &a.Role, &a.Status, &a.AllTenants, &a.TenantIDs, &a.TwoFactorEnabled, &a.LastLoginAt)
	return a, err
}

func (r *AdminOpsRepository) ListAdmins(ctx context.Context) ([]dto.AdminAccount, error) {
	rows, err := r.db(ctx).Query(ctx, queryAdminAccount+` ORDER BY a.created_at, a.id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (dto.AdminAccount, error) { return scanAdminAccount(row) })
}

func (r *AdminOpsRepository) FindAdmin(ctx context.Context, id uuid.UUID) (*dto.AdminAccount, error) {
	a, err := scanAdminAccount(r.db(ctx).QueryRow(ctx, queryAdminAccount+` WHERE a.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrAdminNotFound
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// LockTeam locks the target and every active SUPER_ADMIN in id order, and returns the active SUPER_ADMIN ids.
func (r *AdminOpsRepository) LockTeam(ctx context.Context, target uuid.UUID) ([]uuid.UUID, error) {
	rows, err := r.db(ctx).Query(ctx, `
		SELECT id, role = 'SUPER_ADMIN' AND status = 'ACTIVE' FROM admins
		WHERE id = $1 OR (role = 'SUPER_ADMIN' AND status = 'ACTIVE')
		ORDER BY id FOR NO KEY UPDATE`, target)
	if err != nil {
		return nil, err
	}
	var supers []uuid.UUID
	var id uuid.UUID
	var super bool
	_, err = pgx.ForEachRow(rows, []any{&id, &super}, func() error {
		if super {
			supers = append(supers, id)
		}
		return nil
	})
	return supers, err
}

func (r *AdminOpsRepository) CreateAdmin(ctx context.Context, a *dto.AdminAccount, passwordHash, totpEnc string) error {
	_, err := r.db(ctx).Exec(ctx, `
		INSERT INTO admins (id, email, name, password_hash, totp_secret_enc, role, status, all_tenants)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		a.ID, a.Email, a.Name, passwordHash, totpEnc, a.Role, a.Status, a.AllTenants)
	if database.IsUniqueViolation(err) {
		return ErrDuplicate
	}
	return err
}

// SyncAdmins makes emails the only active admins: it creates the missing ones as SUPER_ADMIN and disables everyone else.
// A listed admin that was disabled by hand stays disabled.
func (r *AdminOpsRepository) SyncAdmins(ctx context.Context, emails []string) (created, disabled int64, err error) {
	err = r.InTx(ctx, func(ctx context.Context) error {
		// '!' is no bcrypt hash, so no password ever matches it.
		tag, err := r.db(ctx).Exec(ctx, `
			INSERT INTO admins (id, email, name, password_hash, role, status, all_tenants)
			SELECT gen_random_uuid(), e, split_part(e, '@', 1), '!', 'SUPER_ADMIN', 'ACTIVE', TRUE FROM unnest($1::text[]) e
			ON CONFLICT (LOWER(email)) DO NOTHING`, emails)
		if err != nil {
			return err
		}
		created = tag.RowsAffected()
		tag, err = r.db(ctx).Exec(ctx, `
			UPDATE admins SET status = 'DISABLED', sessions_revoked_at = GREATEST(sessions_revoked_at, NOW()), updated_at = NOW()
			WHERE status = 'ACTIVE' AND LOWER(email) <> ALL($1::text[])`, emails)
		disabled = tag.RowsAffected()
		return err
	})
	return created, disabled, err
}

func (r *AdminOpsRepository) UpdateAdmin(ctx context.Context, a *dto.AdminAccount) error {
	_, err := r.db(ctx).Exec(ctx, `
		UPDATE admins SET name = $2, role = $3, status = $4, all_tenants = $5, updated_at = NOW() WHERE id = $1`,
		a.ID, a.Name, a.Role, a.Status, a.AllTenants)
	return err
}

// ReplaceScopes returns ErrTenantNotFound when a tenant does not exist.
func (r *AdminOpsRepository) ReplaceScopes(ctx context.Context, adminID uuid.UUID, tenantIDs []uuid.UUID) error {
	if _, err := r.db(ctx).Exec(ctx, `DELETE FROM admin_tenant_scopes WHERE admin_id = $1`, adminID); err != nil {
		return err
	}
	_, err := r.db(ctx).Exec(ctx, `
		INSERT INTO admin_tenant_scopes (admin_id, tenant_id) SELECT DISTINCT $1::uuid, t FROM unnest($2::uuid[]) t`, adminID, tenantIDs)
	if database.IsForeignKeyViolation(err) {
		return ErrTenantNotFound
	}
	return err
}

// RevokeSessions sets the session cut-off; it never moves back, and at is this server's clock like the token's iat.
func (r *AdminOpsRepository) RevokeSessions(ctx context.Context, adminID uuid.UUID, at time.Time) error {
	_, err := r.db(ctx).Exec(ctx, `
		UPDATE admins SET sessions_revoked_at = GREATEST(sessions_revoked_at, $2) WHERE id = $1`, adminID, at)
	return err
}

func (r *AdminOpsRepository) SetCredentials(ctx context.Context, adminID uuid.UUID, passwordHash, totpEnc string) error {
	_, err := r.db(ctx).Exec(ctx, `
		UPDATE admins SET password_hash = $2, totp_secret_enc = $3, updated_at = NOW() WHERE id = $1`, adminID, passwordHash, totpEnc)
	return err
}

// ChangePassword returns ErrAdminNotFound when the admin was disabled or the old hash is no longer current.
func (r *AdminOpsRepository) ChangePassword(ctx context.Context, adminID uuid.UUID, oldHash, newHash string) error {
	cmd, err := r.db(ctx).Exec(ctx, `
		UPDATE admins SET password_hash = $3, updated_at = NOW()
		WHERE id = $1 AND password_hash = $2 AND status = 'ACTIVE'`, adminID, oldHash, newHash)
	if err == nil && cmd.RowsAffected() == 0 {
		return ErrAdminNotFound
	}
	return err
}
