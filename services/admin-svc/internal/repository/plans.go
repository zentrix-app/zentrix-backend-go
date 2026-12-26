package repository

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
)

// MeteredLimits are the plan limits that /admin/usage can measure.
var MeteredLimits = []string{"members", "trades", "payouts", "operators"}

// Limits caps each metered dimension; nil means unlimited.
type Limits map[string]*int64

func (l Limits) equal(o Limits) bool {
	return maps.EqualFunc(l, o, func(a, b *int64) bool {
		return a == b || (a != nil && b != nil && *a == *b)
	})
}

// PlanInput is the editable part of a plan.
type PlanInput struct {
	Tier            string          `json:"tier"`
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	MonthlyPriceUSD decimal.Decimal `json:"monthly_price_usd"`
	RevenueSharePct decimal.Decimal `json:"revenue_share_pct"`
	Limits          Limits          `json:"limits"`
	Features        []string        `json:"features"`
	IsPublic        bool            `json:"is_public"`
}

func (p PlanInput) sameTerms(o PlanInput) bool {
	return p.MonthlyPriceUSD.Equal(o.MonthlyPriceUSD) && p.RevenueSharePct.Equal(o.RevenueSharePct)
}

func (p PlanInput) equal(o PlanInput) bool {
	return p.sameTerms(o) && p.Tier == o.Tier && p.Name == o.Name && p.Description == o.Description &&
		p.IsPublic == o.IsPublic && p.Limits.equal(o.Limits) && slices.Equal(p.Features, o.Features)
}

type Plan struct {
	ID uuid.UUID `json:"id"`
	PlanInput
	// TenantCount counts live subscriptions among the tenants the caller may see.
	TenantCount int64 `json:"tenant_count"`
}

const queryPlans = `
SELECT p.id, p.tier, p.name, p.description, p.monthly_price_usd, p.revenue_share_pct, p.limits, p.features, p.is_public,
       (SELECT COUNT(*) FROM subscriptions s WHERE s.plan_id = p.id AND s.ended_at IS NULL
         AND ($1::uuid[] IS NULL OR s.tenant_id = ANY($1::uuid[])))
FROM plans p WHERE p.archived_at IS NULL`

func scanPlan(row pgx.CollectableRow) (Plan, error) {
	var p Plan
	err := row.Scan(&p.ID, &p.Tier, &p.Name, &p.Description, &p.MonthlyPriceUSD, &p.RevenueSharePct,
		&p.Limits, &p.Features, &p.IsPublic, &p.TenantCount)
	return p, err
}

// ListPlans returns the plans on offer, cheapest first; publicOnly keeps public plans and those the scope subscribes to.
func (r *Repository) ListPlans(ctx context.Context, scope []uuid.UUID, publicOnly bool) ([]Plan, error) {
	cond := ""
	if publicOnly {
		cond = " AND (p.is_public OR EXISTS (SELECT 1 FROM subscriptions s WHERE s.plan_id = p.id AND s.ended_at IS NULL AND s.tenant_id = ANY($1::uuid[])))"
	}
	return collect(ctx, r, queryPlans+cond+" ORDER BY p.monthly_price_usd, p.created_at", []any{scope}, scanPlan)
}

func (r *Repository) getPlan(ctx context.Context, id uuid.UUID) (*Plan, error) {
	list, err := collect(ctx, r, queryPlans+" AND p.id = $2", []any{[]uuid.UUID(nil), id}, scanPlan)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrNotFound
	}
	return &list[0], nil
}

func (r *Repository) CreatePlan(ctx context.Context, admin uuid.UUID, in PlanInput) (*Plan, error) {
	var out *Plan
	err := r.inTx(ctx, func(ctx context.Context) error {
		id := uuid.New()
		if _, err := r.q(ctx).Exec(ctx, `
			INSERT INTO plans (id, tier, name, description, monthly_price_usd, revenue_share_pct, limits, features, is_public)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, id, in.Tier, in.Name, in.Description,
			in.MonthlyPriceUSD, in.RevenueSharePct, in.Limits, in.Features, in.IsPublic); err != nil {
			return err
		}
		var err error
		if out, err = r.getPlan(ctx, id); err != nil {
			return err
		}
		return r.auditPlan(ctx, admin, "plan.create", id, nil, in)
	})
	return out, err
}

func (r *Repository) auditPlan(ctx context.Context, admin uuid.UUID, action string, id uuid.UUID, before, after any) error {
	return adminaccess.Record(ctx, r.db, adminaccess.Entry{AdminID: admin, Action: action, Category: adminaccess.CategoryBilling,
		TargetType: "PLAN", TargetID: id.String(), OldValue: before, NewValue: after})
}

// UpdatePlan applies patch to a plan; new price or share terms open new subscription rows and leave the old ones as captured.
func (r *Repository) UpdatePlan(ctx context.Context, admin, id uuid.UUID, now func() time.Time, patch func(*PlanInput) error) (*Plan, error) {
	var out *Plan
	err := r.inTx(ctx, func(ctx context.Context) error {
		if err := r.lockBilling(ctx); err != nil {
			return err
		}
		cur, err := r.getPlan(ctx, id)
		if err != nil {
			return err
		}
		next := cur.PlanInput
		if err := patch(&next); err != nil {
			return err
		}
		if next.equal(cur.PlanInput) {
			out = cur
			return nil
		}
		if !next.sameTerms(cur.PlanInput) {
			if err := r.reopenOnNewTerms(ctx, cur, next, now()); err != nil {
				return err
			}
		}
		if _, err := r.q(ctx).Exec(ctx, `
			UPDATE plans SET tier = $2, name = $3, description = $4, monthly_price_usd = $5, revenue_share_pct = $6,
			       limits = $7, features = $8, is_public = $9, updated_at = NOW()
			WHERE id = $1`, id, next.Tier, next.Name, next.Description, next.MonthlyPriceUSD, next.RevenueSharePct,
			next.Limits, next.Features, next.IsPublic); err != nil {
			return err
		}
		if out, err = r.getPlan(ctx, id); err != nil {
			return err
		}
		return r.auditPlan(ctx, admin, "plan.update", id, cur.PlanInput, next)
	})
	return out, err
}

// reopenOnNewTerms closes the plan's live rows now and reopens them with the new terms; the running period stays as charged.
func (r *Repository) reopenOnNewTerms(ctx context.Context, cur *Plan, next PlanInput, now time.Time) error {
	live, err := r.subscriptionRows(ctx, "s.plan_id = $1 AND s.ended_at IS NULL", cur.ID)
	if err != nil {
		return err
	}
	shareChanged := !next.RevenueSharePct.Equal(cur.RevenueSharePct)
	for i := range live {
		s := live[i]
		// A negotiated price hides a list price change
		if s.CustomPrice != nil && !shareChanged {
			continue
		}
		at := notBefore(now, s.StartedAt)
		if err := r.endSubscription(ctx, s.ID, at, s.Status); err != nil {
			return err
		}
		s.PeriodStart, s.PeriodEnd = s.periodAt(at)
		s.ID, s.StartedAt, s.PlanPrice, s.SharePct = uuid.New(), at, next.MonthlyPriceUSD, next.RevenueSharePct
		if err := r.insertSubscription(ctx, &s); err != nil {
			return err
		}
	}
	return nil
}

// ArchivePlan hides a plan nobody is subscribed to; history keeps pointing at it.
func (r *Repository) ArchivePlan(ctx context.Context, admin, id uuid.UUID) error {
	return r.inTx(ctx, func(ctx context.Context) error {
		if err := r.lockBilling(ctx); err != nil {
			return err
		}
		cur, err := r.getPlan(ctx, id)
		if err != nil {
			return err
		}
		if cur.TenantCount > 0 {
			return fmt.Errorf("%w: plan is used by %d tenant(s)", ErrConflict, cur.TenantCount)
		}
		if _, err := r.q(ctx).Exec(ctx, `UPDATE plans SET archived_at = NOW(), updated_at = NOW() WHERE id = $1`, id); err != nil {
			return err
		}
		return r.auditPlan(ctx, admin, "plan.archive", id, cur.PlanInput, nil)
	})
}

func notBefore(t, floor time.Time) time.Time {
	if t.Before(floor) {
		return floor
	}
	return t
}

func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }
