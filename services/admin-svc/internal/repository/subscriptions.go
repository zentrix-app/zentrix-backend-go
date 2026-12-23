package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
)

// Subscription is a tenant's live subscription, or its last one when canceled.
type Subscription struct {
	ID                 uuid.UUID        `json:"id"`
	TenantID           uuid.UUID        `json:"tenant_id"`
	TenantCode         string           `json:"tenant_code"`
	PlanID             uuid.UUID        `json:"plan_id"`
	PlanName           string           `json:"plan_name"`
	PlanTier           string           `json:"plan_tier"`
	Status             string           `json:"status"`
	Cycle              string           `json:"cycle"`
	CustomPriceUSD     *decimal.Decimal `json:"custom_price_usd"`
	MonthlyPriceUSD    decimal.Decimal  `json:"monthly_price_usd"`
	RevenueSharePct    decimal.Decimal  `json:"revenue_share_pct"`
	StartedAt          time.Time        `json:"started_at"`
	CurrentPeriodStart time.Time        `json:"current_period_start"`
	CurrentPeriodEnd   time.Time        `json:"current_period_end"`
	TrialEndsAt        *time.Time       `json:"trial_ends_at"`
	EndedAt            *time.Time       `json:"ended_at"`
}

// SubscriptionInput replaces a tenant's subscription terms.
type SubscriptionInput struct {
	PlanID         uuid.UUID
	Cycle          string
	CustomPriceUSD *decimal.Decimal
	TrialEndsAt    *time.Time
}

const subColumns = `s.id, s.tenant_id, t.code, s.plan_id, p.name, p.tier, s.monthly_price_usd, s.revenue_share_pct, s.cycle,
       s.custom_price_usd, s.status, s.started_at, s.current_period_start, s.current_period_end, s.trial_ends_at, s.ended_at`

const subFrom = ` FROM subscriptions s JOIN tenants t ON t.id = s.tenant_id JOIN plans p ON p.id = s.plan_id`

func (s *subRow) dest() []any {
	return []any{&s.ID, &s.TenantID, &s.TenantCode, &s.PlanID, &s.PlanName, &s.PlanTier, &s.PlanPrice, &s.SharePct, &s.Cycle,
		&s.CustomPrice, &s.Status, &s.StartedAt, &s.PeriodStart, &s.PeriodEnd, &s.TrialEndsAt, &s.EndedAt}
}

func (r *Repository) subscriptionRows(ctx context.Context, cond string, args ...any) ([]subRow, error) {
	return collect(ctx, r, "SELECT "+subColumns+subFrom+" WHERE "+cond+" ORDER BY s.tenant_id, s.started_at, s.id", args,
		func(row pgx.CollectableRow) (subRow, error) {
			var s subRow
			return s, row.Scan(s.dest()...)
		})
}

func (s *subRow) view(now time.Time, overdue bool) Subscription {
	out := Subscription{ID: s.ID, TenantID: s.TenantID, TenantCode: s.TenantCode, PlanID: s.PlanID, PlanName: s.PlanName,
		PlanTier: s.PlanTier, Cycle: s.Cycle, CustomPriceUSD: s.CustomPrice, MonthlyPriceUSD: s.monthlyPrice(),
		RevenueSharePct: s.SharePct, StartedAt: s.StartedAt, TrialEndsAt: s.TrialEndsAt, EndedAt: s.EndedAt}
	at := notBefore(now, s.StartedAt)
	switch {
	case s.EndedAt != nil:
		out.Status, at = SubCanceled, *s.EndedAt
	case s.TrialEndsAt != nil && s.TrialEndsAt.After(now):
		out.Status = SubTrialing
	case overdue:
		out.Status = SubPastDue
	default:
		out.Status = SubActive
	}
	out.CurrentPeriodStart, out.CurrentPeriodEnd = s.periodAt(at)
	return out
}

// ListSubscriptions returns one row per tenant in scope that has or had a subscription.
func (r *Repository) ListSubscriptions(ctx context.Context, scope []uuid.UUID, now time.Time) ([]Subscription, error) {
	return collect(ctx, r, `SELECT * FROM (SELECT DISTINCT ON (s.tenant_id) `+subColumns+`,
		  EXISTS (SELECT 1 FROM invoices i WHERE i.tenant_id = s.tenant_id AND i.status = 'SENT' AND i.due_at <= $2)`+
		subFrom+` WHERE `+inScope("s.tenant_id", 1)+`
		ORDER BY s.tenant_id, s.ended_at DESC NULLS FIRST, s.started_at DESC) x ORDER BY 3`,
		[]any{scope, now}, func(row pgx.CollectableRow) (Subscription, error) {
			var s subRow
			var overdue bool
			if err := row.Scan(append(s.dest(), &overdue)...); err != nil {
				return Subscription{}, err
			}
			return s.view(now, overdue), nil
		})
}

func (r *Repository) tenantSubscription(ctx context.Context, tenant uuid.UUID, now time.Time) (*Subscription, error) {
	list, err := r.ListSubscriptions(ctx, []uuid.UUID{tenant}, now)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrNotFound
	}
	return &list[0], nil
}

func (r *Repository) endSubscription(ctx context.Context, id uuid.UUID, at time.Time, status string) error {
	_, err := r.q(ctx).Exec(ctx, `UPDATE subscriptions SET ended_at = $2, status = $3, updated_at = NOW() WHERE id = $1`, id, at, status)
	return err
}

func (r *Repository) insertSubscription(ctx context.Context, s *subRow) error {
	_, err := r.q(ctx).Exec(ctx, `
		INSERT INTO subscriptions (id, tenant_id, plan_id, status, cycle, custom_price_usd, started_at,
		                           current_period_start, current_period_end, trial_ends_at, monthly_price_usd, revenue_share_pct)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`, s.ID, s.TenantID, s.PlanID, s.Status, s.Cycle, s.CustomPrice,
		s.StartedAt, s.PeriodStart, s.PeriodEnd, s.TrialEndsAt, s.PlanPrice, s.SharePct)
	return err
}

// liveSubscription returns nil when the tenant has none.
func (r *Repository) liveSubscription(ctx context.Context, tenant uuid.UUID) (*subRow, error) {
	rows, err := r.subscriptionRows(ctx, "s.tenant_id = $1 AND s.ended_at IS NULL", tenant)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// nextSubscription builds the row that replaces live (nil when none); it returns nil when nothing changes.
func nextSubscription(live *subRow, tenant uuid.UUID, in SubscriptionInput, now time.Time) (*subRow, error) {
	trial := in.TrialEndsAt
	if trial != nil && !trial.After(now) {
		// A client may send back the finished trial of the current row
		if live == nil || live.TrialEndsAt == nil || !live.TrialEndsAt.Equal(*trial) {
			return nil, fmt.Errorf("%w: trial_ends_at must be in the future", ErrInvalid)
		}
		trial = nil
	}
	paying := live != nil && live.paidAt(now)
	if trial != nil && paying {
		return nil, fmt.Errorf("%w: tenant already has a paid subscription, a trial cannot start", ErrInvalid)
	}
	if live != nil && live.PlanID == in.PlanID && live.Cycle == in.Cycle && sameDecimal(live.CustomPrice, in.CustomPriceUSD) &&
		((trial == nil && paying) || (trial != nil && live.TrialEndsAt != nil && live.TrialEndsAt.Equal(*trial))) {
		return nil, nil
	}
	s := &subRow{ID: uuid.New(), TenantID: tenant, PlanID: in.PlanID, Cycle: in.Cycle, CustomPrice: in.CustomPriceUSD,
		Status: SubActive, StartedAt: now, PeriodStart: now, TrialEndsAt: trial}
	switch {
	case trial != nil:
		s.Status, s.PeriodEnd = SubTrialing, *trial
	case paying:
		// The running period is already charged, so new terms bill from the next one
		s.PeriodStart, s.PeriodEnd = live.periodAt(now)
	default:
		s.PeriodEnd = addMonths(now, s.cycleMonths())
	}
	return s, nil
}

func sameDecimal(a, b *decimal.Decimal) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && a.Equal(*b))
}

// SetSubscription closes the tenant's live row and opens one with the new terms.
func (r *Repository) SetSubscription(ctx context.Context, admin, tenant uuid.UUID, in SubscriptionInput, clock func() time.Time) (*Subscription, error) {
	var out *Subscription
	err := r.inTx(ctx, func(ctx context.Context) error {
		if err := r.lockBilling(ctx); err != nil {
			return err
		}
		if err := r.requireTenant(ctx, tenant); err != nil {
			return err
		}
		plan, err := r.getPlan(ctx, in.PlanID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return fmt.Errorf("%w: plan does not exist or is archived", ErrInvalid)
			}
			return err
		}
		live, err := r.liveSubscription(ctx, tenant)
		if err != nil {
			return err
		}
		now := clock()
		var before any
		if live != nil {
			now = notBefore(now, live.StartedAt)
			before = live.view(now, false)
		}
		next, err := nextSubscription(live, tenant, in, now)
		if err != nil {
			return err
		}
		if next != nil {
			next.PlanPrice, next.SharePct = plan.MonthlyPriceUSD, plan.RevenueSharePct
			if live != nil {
				if err := r.endSubscription(ctx, live.ID, now, live.Status); err != nil {
					return err
				}
			}
			if err := r.insertSubscription(ctx, next); err != nil {
				return err
			}
		}
		if out, err = r.tenantSubscription(ctx, tenant, now); err != nil || next == nil {
			return err
		}
		return r.auditSubscription(ctx, admin, "subscription.set", tenant, before, out)
	})
	return out, err
}

// CancelSubscription ends the tenant's live subscription now.
func (r *Repository) CancelSubscription(ctx context.Context, admin, tenant uuid.UUID, clock func() time.Time) error {
	return r.inTx(ctx, func(ctx context.Context) error {
		if err := r.lockBilling(ctx); err != nil {
			return err
		}
		live, err := r.liveSubscription(ctx, tenant)
		if err != nil {
			return err
		}
		if live == nil {
			return ErrNotFound
		}
		now := notBefore(clock(), live.StartedAt)
		before := live.view(now, false)
		if err := r.endSubscription(ctx, live.ID, now, SubCanceled); err != nil {
			return err
		}
		return r.auditSubscription(ctx, admin, "subscription.cancel", tenant, before, map[string]any{"status": SubCanceled, "ended_at": now})
	})
}

func (r *Repository) auditSubscription(ctx context.Context, admin uuid.UUID, action string, tenant uuid.UUID, before, after any) error {
	return adminaccess.Record(ctx, r.db, adminaccess.Entry{AdminID: admin, Action: action, Category: adminaccess.CategoryBilling,
		TenantID: &tenant, TargetType: "SUBSCRIPTION", TargetID: tenant.String(), OldValue: before, NewValue: after})
}

func (r *Repository) requireTenant(ctx context.Context, id uuid.UUID) error {
	var ok bool
	if err := r.q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tenants WHERE id = $1)`, id).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	return nil
}
