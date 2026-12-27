package repository

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
)

// AuditFilter narrows the audit log; Platform also returns entries tied to no tenant.
type AuditFilter struct {
	Filter
	Category string
	AdminID  *uuid.UUID
	Platform bool
}

type AuditLog struct {
	ID         uuid.UUID       `json:"id"`
	AdminID    *uuid.UUID      `json:"admin_id"`
	AdminEmail *string         `json:"admin_email"`
	AdminName  *string         `json:"admin_name"`
	Action     string          `json:"action"`
	Category   string          `json:"category"`
	TenantID   *uuid.UUID      `json:"tenant_id"`
	TenantCode *string         `json:"tenant_code"`
	TargetType string          `json:"target_type"`
	TargetID   string          `json:"target_id"`
	OldValue   json.RawMessage `json:"old_value" swaggertype:"object"`
	NewValue   json.RawMessage `json:"new_value" swaggertype:"object"`
	IPAddress  *string         `json:"ip_address"`
	UserAgent  *string         `json:"user_agent"`
	CreatedAt  time.Time       `json:"created_at"`
}

// ListAuditLogs returns admin actions, newest first.
func (r *Repository) ListAuditLogs(ctx context.Context, f AuditFilter) ([]AuditLog, int64, error) {
	w := &where{}
	w.scope("l.tenant_id", f.Filter)
	if !f.Platform {
		w.conds = append(w.conds, "l.tenant_id IS NOT NULL")
	}
	if f.Category != "" {
		w.add("l.category = %s", f.Category)
	}
	if f.AdminID != nil {
		w.add("l.admin_id = %s", *f.AdminID)
	}
	if f.From != nil {
		w.add("l.created_at >= %s", *f.From)
	}
	if f.To != nil {
		w.add("l.created_at < %s", *f.To)
	}
	var total int64
	if err := r.q(ctx).QueryRow(ctx, "SELECT COUNT(*) FROM admin_audit_logs l "+w.sql(), w.args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	list, err := collect(ctx, r, `
		SELECT l.id, l.admin_id, a.email, a.name, l.action, l.category, l.tenant_id, t.code, l.target_type, l.target_id,
		       l.old_value, l.new_value, l.ip_address, l.user_agent, l.created_at
		FROM admin_audit_logs l LEFT JOIN admins a ON a.id = l.admin_id LEFT JOIN tenants t ON t.id = l.tenant_id `+w.sql()+
		" ORDER BY l.created_at DESC, l.id "+w.page(f.Filter), w.args, func(row pgx.CollectableRow) (AuditLog, error) {
		var l AuditLog
		return l, row.Scan(&l.ID, &l.AdminID, &l.AdminEmail, &l.AdminName, &l.Action, &l.Category, &l.TenantID, &l.TenantCode,
			&l.TargetType, &l.TargetID, &l.OldValue, &l.NewValue, &l.IPAddress, &l.UserAgent, &l.CreatedAt)
	})
	return list, total, err
}

// Usage counts one tenant's metered activity in a month next to its plan limits.
type Usage struct {
	TenantID    uuid.UUID  `json:"tenant_id"`
	TenantCode  string     `json:"tenant_code"`
	Month       string     `json:"month"`
	PeriodStart time.Time  `json:"period_start"`
	PeriodEnd   time.Time  `json:"period_end"`
	PlanID      *uuid.UUID `json:"plan_id"`
	Members     int64      `json:"members"`
	Trades      int64      `json:"trades"`
	Payouts     int64      `json:"payouts"`
	Operators   int64      `json:"operators"`
	// Limits is nil when no plan covers the month's end.
	Limits Limits `json:"limits"`
}

// ListUsage reports usage per tenant in scope for the month starting at month; operators is today's count.
func (r *Repository) ListUsage(ctx context.Context, scope []uuid.UUID, month, now time.Time) ([]Usage, error) {
	end := addMonths(month, 1)
	at := now
	if !end.After(now) {
		at = end.Add(-time.Microsecond)
	}
	return collect(ctx, r, `
		SELECT t.id, t.code, p.id, p.limits,
		       (SELECT COUNT(*) FROM tenant_users tu WHERE tu.tenant_id = t.id AND tu.created_at < $3),
		       (SELECT COUNT(*) FROM transactions x WHERE x.tenant_id = t.id AND x.type = 'TRADE' AND x.close_time >= $2 AND x.close_time < $3),
		       (SELECT COUNT(*) FROM withdrawals w WHERE w.tenant_id = t.id AND w.status <> 'FAILED' AND w.requested_at >= $2 AND w.requested_at < $3),
		       (SELECT COUNT(*) FROM admins a WHERE a.role = 'OPERATOR' AND a.status = 'ACTIVE' AND (a.all_tenants
		          OR EXISTS (SELECT 1 FROM admin_tenant_scopes sc WHERE sc.admin_id = a.id AND sc.tenant_id = t.id)))
		FROM tenants t
		LEFT JOIN subscriptions s ON s.tenant_id = t.id AND s.started_at <= $4 AND (s.ended_at IS NULL OR s.ended_at > $4)
		LEFT JOIN plans p ON p.id = s.plan_id
		WHERE `+inScope("t.id", 1)+` ORDER BY t.code`, []any{scope, month, end, at}, func(row pgx.CollectableRow) (Usage, error) {
		u := Usage{Month: month.Format(MonthLayout), PeriodStart: month, PeriodEnd: end}
		return u, row.Scan(&u.TenantID, &u.TenantCode, &u.PlanID, &u.Limits, &u.Members, &u.Trades, &u.Payouts, &u.Operators)
	})
}

type FlagOverride struct {
	TenantID uuid.UUID `json:"tenant_id"`
	Enabled  bool      `json:"enabled"`
}

type FeatureFlag struct {
	Key            string         `json:"key"`
	Name           string         `json:"name"`
	Description    string         `json:"description"`
	Enabled        bool           `json:"enabled"`
	Overrides      []FlagOverride `json:"overrides"`
	UpdatedBy      *uuid.UUID     `json:"updated_by"`
	UpdatedByEmail *string        `json:"updated_by_email"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

const queryFlags = `
SELECT f.key, f.name, f.description, f.enabled, f.updated_by, a.email, f.updated_at,
       COALESCE((SELECT jsonb_agg(jsonb_build_object('tenant_id', o.tenant_id, 'enabled', o.enabled) ORDER BY o.tenant_id)
         FROM feature_flag_overrides o WHERE o.flag_key = f.key AND ($1::uuid[] IS NULL OR o.tenant_id = ANY($1::uuid[]))), '[]')
FROM feature_flags f LEFT JOIN admins a ON a.id = f.updated_by`

func scanFlag(row pgx.CollectableRow) (FeatureFlag, error) {
	var f FeatureFlag
	return f, row.Scan(&f.Key, &f.Name, &f.Description, &f.Enabled, &f.UpdatedBy, &f.UpdatedByEmail, &f.UpdatedAt, &f.Overrides)
}

// ListFlags returns every flag with the overrides of the tenants in scope.
func (r *Repository) ListFlags(ctx context.Context, scope []uuid.UUID) ([]FeatureFlag, error) {
	return collect(ctx, r, queryFlags+" ORDER BY f.key", []any{scope}, scanFlag)
}

func (r *Repository) getFlag(ctx context.Context, key string) (*FeatureFlag, error) {
	list, err := collect(ctx, r, queryFlags+" WHERE f.key = $2", []any{[]uuid.UUID(nil), key}, scanFlag)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrNotFound
	}
	return &list[0], nil
}

// changeFlag locks the flag, writes old -> next with write, and audits it; an unchanged value writes nothing.
func (r *Repository) changeFlag(ctx context.Context, admin uuid.UUID, action, key string, tenant *uuid.UUID, next *bool,
	current func(*FeatureFlag) *bool, write func(ctx context.Context) error) (*FeatureFlag, error) {
	var out *FeatureFlag
	err := r.inTx(ctx, func(ctx context.Context) error {
		if err := r.q(ctx).QueryRow(ctx, `SELECT key FROM feature_flags WHERE key = $1 FOR UPDATE`, key).Scan(&key); err != nil {
			if isNoRows(err) {
				return ErrNotFound
			}
			return err
		}
		if tenant != nil {
			if err := r.requireTenant(ctx, *tenant); err != nil {
				return err
			}
		}
		cur, err := r.getFlag(ctx, key)
		if err != nil {
			return err
		}
		old := current(cur)
		if (old == nil) == (next == nil) && (old == nil || *old == *next) {
			out = cur
			return nil
		}
		if err := write(ctx); err != nil {
			return err
		}
		if _, err := r.q(ctx).Exec(ctx, `UPDATE feature_flags SET updated_by = $2, updated_at = NOW() WHERE key = $1`, key, admin); err != nil {
			return err
		}
		if out, err = r.getFlag(ctx, key); err != nil {
			return err
		}
		return adminaccess.Record(ctx, r.db, adminaccess.Entry{AdminID: admin, Action: action, Category: adminaccess.CategoryFlag,
			TenantID: tenant, TargetType: "FEATURE_FLAG", TargetID: key, OldValue: flagValue(old), NewValue: flagValue(next)})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func flagValue(v *bool) any {
	if v == nil {
		return nil
	}
	return map[string]bool{"enabled": *v}
}

func overrideOf(tenant uuid.UUID) func(*FeatureFlag) *bool {
	return func(f *FeatureFlag) *bool {
		for i := range f.Overrides {
			if f.Overrides[i].TenantID == tenant {
				return &f.Overrides[i].Enabled
			}
		}
		return nil
	}
}

func (r *Repository) SetFlag(ctx context.Context, admin uuid.UUID, key string, enabled bool) (*FeatureFlag, error) {
	return r.changeFlag(ctx, admin, "flag.update", key, nil, &enabled, func(f *FeatureFlag) *bool { return &f.Enabled },
		func(ctx context.Context) error {
			_, err := r.q(ctx).Exec(ctx, `UPDATE feature_flags SET enabled = $2 WHERE key = $1`, key, enabled)
			return err
		})
}

func (r *Repository) SetFlagOverride(ctx context.Context, admin uuid.UUID, key string, tenant uuid.UUID, enabled bool) (*FeatureFlag, error) {
	return r.changeFlag(ctx, admin, "flag.override.set", key, &tenant, &enabled, overrideOf(tenant), func(ctx context.Context) error {
		_, err := r.q(ctx).Exec(ctx, `INSERT INTO feature_flag_overrides (flag_key, tenant_id, enabled) VALUES ($1, $2, $3)
			ON CONFLICT (flag_key, tenant_id) DO UPDATE SET enabled = EXCLUDED.enabled`, key, tenant, enabled)
		return err
	})
}

func (r *Repository) DeleteFlagOverride(ctx context.Context, admin uuid.UUID, key string, tenant uuid.UUID) error {
	_, err := r.changeFlag(ctx, admin, "flag.override.delete", key, &tenant, nil, overrideOf(tenant), func(ctx context.Context) error {
		_, err := r.q(ctx).Exec(ctx, `DELETE FROM feature_flag_overrides WHERE flag_key = $1 AND tenant_id = $2`, key, tenant)
		return err
	})
	return err
}
