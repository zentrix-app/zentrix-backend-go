// Package repository stores partner API keys, webhook endpoints and deliveries, and reads one tenant's data for its own systems.
package repository

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/api"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
)

var (
	errNoCipher  = api.Refuse(http.StatusServiceUnavailable, "encryption_not_configured", "DATA_ENCRYPTION_KEY is not configured, secrets cannot be stored")
	errRevoked   = api.Refuse(http.StatusConflict, "key_already_revoked", "the key is already revoked")
	errDisabled  = api.Refuse(http.StatusConflict, "webhook_disabled", "the webhook is disabled")
	errSending   = api.Refuse(http.StatusConflict, "delivery_in_progress", "the delivery is already being sent")
	errDelivered = api.Refuse(http.StatusConflict, "delivery_already_delivered", "the delivery already succeeded")
)

// DB is a pool that can also open transactions, as *pgxpool.Pool does.
type DB interface {
	database.DBTX
	database.Transactor
}

type Repository struct {
	db     DB
	cipher *security.Cipher
}

// New returns a repository; without a cipher webhook secrets can be neither stored nor read.
func New(db DB, cipher *security.Cipher) *Repository {
	return &Repository{db: db, cipher: cipher}
}

func (r *Repository) q(ctx context.Context) database.DBTX {
	return database.ResolveExecutor(ctx, r.db, nil)
}

func (r *Repository) inTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return database.WithinTransaction(ctx, r.db, fn)
}

func collect[T any](ctx context.Context, r *Repository, sql string, args []any, scan pgx.RowToFunc[T]) ([]T, error) {
	rows, err := r.q(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, scan)
	if err != nil {
		return nil, err
	}
	if list == nil {
		list = []T{}
	}
	return list, nil
}

// one returns the single row of sql, or api.ErrNotFound.
func one[T any](ctx context.Context, r *Repository, sql string, args []any, scan pgx.RowToFunc[T]) (*T, error) {
	list, err := collect(ctx, r, sql, args, scan)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, api.ErrNotFound
	}
	return &list[0], nil
}

func (r *Repository) requireTenant(ctx context.Context, tenant uuid.UUID) error {
	var found bool
	if err := r.q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tenants WHERE id = $1)`, tenant).Scan(&found); err != nil {
		return err
	}
	if !found {
		return api.ErrNotFound
	}
	return nil
}

func (r *Repository) audit(ctx context.Context, admin, tenant uuid.UUID, action, targetType string, target uuid.UUID, before, after any) error {
	return adminaccess.Record(ctx, r.db, adminaccess.Entry{AdminID: admin, Action: action, Category: adminaccess.CategoryPartner,
		TenantID: &tenant, TargetType: targetType, TargetID: target.String(), OldValue: before, NewValue: after})
}

const KeyRevoked = "REVOKED"

type APIKey struct {
	ID         uuid.UUID  `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	Scopes     []string   `json:"scopes"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	Status     string     `json:"status"`
}

func (k APIKey) auditValue() map[string]any {
	return map[string]any{"name": k.Name, "prefix": k.Prefix, "scopes": k.Scopes}
}

const keyColumns = `id, name, prefix, scopes, created_at, last_used_at, CASE WHEN revoked_at IS NULL THEN 'ACTIVE' ELSE '` + KeyRevoked + `' END`

func scanKey(row pgx.CollectableRow) (APIKey, error) {
	var k APIKey
	err := row.Scan(&k.ID, &k.Name, &k.Prefix, &k.Scopes, &k.CreatedAt, &k.LastUsedAt, &k.Status)
	return k, err
}

// ListKeys returns the tenant's keys, live ones first, newest first.
func (r *Repository) ListKeys(ctx context.Context, tenant uuid.UUID) ([]APIKey, error) {
	return collect(ctx, r, `SELECT `+keyColumns+` FROM partner_api_keys WHERE tenant_id = $1
		ORDER BY revoked_at IS NOT NULL, created_at DESC, id`, []any{tenant}, scanKey)
}

// KeyInput is a new key; Hash is the SHA-256 of the secret, which itself is never stored.
type KeyInput struct {
	Name   string
	Prefix string
	Hash   []byte
	Scopes []string
}

func (r *Repository) CreateKey(ctx context.Context, admin, tenant uuid.UUID, in KeyInput) (*APIKey, error) {
	var out *APIKey
	err := r.inTx(ctx, func(ctx context.Context) error {
		if err := r.requireTenant(ctx, tenant); err != nil {
			return err
		}
		var err error
		if out, err = one(ctx, r, `INSERT INTO partner_api_keys (tenant_id, name, prefix, key_hash, scopes, created_by)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING `+keyColumns,
			[]any{tenant, in.Name, in.Prefix, in.Hash, in.Scopes, admin}, scanKey); err != nil {
			return err
		}
		return r.audit(ctx, admin, tenant, "partner.key.create", "PARTNER_KEY", out.ID, nil, out.auditValue())
	})
	return out, err
}

func (r *Repository) RevokeKey(ctx context.Context, admin, tenant, id uuid.UUID) (*APIKey, error) {
	var out *APIKey
	err := r.inTx(ctx, func(ctx context.Context) error {
		cur, err := one(ctx, r, `SELECT `+keyColumns+` FROM partner_api_keys WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, []any{id, tenant}, scanKey)
		if err != nil {
			return err
		}
		if cur.Status == KeyRevoked {
			return errRevoked
		}
		if out, err = one(ctx, r, `UPDATE partner_api_keys SET revoked_at = NOW() WHERE id = $1 RETURNING `+keyColumns, []any{id}, scanKey); err != nil {
			return err
		}
		return r.audit(ctx, admin, tenant, "partner.key.revoke", "PARTNER_KEY", id, cur.auditValue(), nil)
	})
	return out, err
}

// KeyAccess is what a presented key may do right now.
type KeyAccess struct {
	ID           uuid.UUID
	TenantID     uuid.UUID
	Scopes       []string
	TenantActive bool
}

// lastUsedEvery limits last_used_at to one write per key and minute.
const lastUsedEvery = time.Minute

// Authenticate finds a live key by hash, or returns api.ErrNotFound. The hash is of a 256-bit random secret,
// so the timing of the index lookup tells a caller nothing it could use.
func (r *Repository) Authenticate(ctx context.Context, hash []byte) (*KeyAccess, error) {
	var a KeyAccess
	var stale bool
	err := r.db.QueryRow(ctx, `
		SELECT k.id, k.tenant_id, k.scopes, t.status = 'ACTIVE', COALESCE(k.last_used_at < NOW() - make_interval(secs => $2), TRUE)
		FROM partner_api_keys k JOIN tenants t ON t.id = k.tenant_id
		WHERE k.key_hash = $1 AND k.revoked_at IS NULL`, hash, lastUsedEvery.Seconds()).
		Scan(&a.ID, &a.TenantID, &a.Scopes, &a.TenantActive, &stale)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, api.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("load partner key: %w", err)
	}
	if stale {
		if _, err := r.db.Exec(ctx, `UPDATE partner_api_keys SET last_used_at = NOW() WHERE id = $1`, a.ID); err != nil {
			return nil, fmt.Errorf("mark partner key used: %w", err)
		}
	}
	return &a, nil
}

// auditURL keeps only the host: the path and query of a webhook URL may carry a token.
func auditURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}
