package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

const (
	CycleMonthly = "MONTHLY"
	CycleYearly  = "YEARLY"

	SubTrialing = "TRIALING"
	SubActive   = "ACTIVE"
	SubPastDue  = "PAST_DUE"
	SubCanceled = "CANCELED"

	LinePlanFee      = "PLAN_FEE"
	LineRevenueShare = "REVENUE_SHARE"

	// MonthLayout is the YYYY-MM form of a billing month.
	MonthLayout = "2006-01"

	usdPlaces    = 2
	monthsInYear = 12
)

// billingLockKey serializes plan, subscription and invoice generation writes, which all read each other's rows.
const billingLockKey int64 = 0x7A785F62696C6C

func (r *Repository) lockBilling(ctx context.Context) error {
	_, err := r.q(ctx).Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, billingLockKey)
	return err
}

func reportLocation() *time.Location {
	loc, err := time.LoadLocation(ReportTimeZone)
	if err != nil {
		return time.FixedZone(ReportTimeZone, 7*60*60)
	}
	return loc
}

// MonthOf is midnight of the 1st of t's month in ReportTimeZone.
func MonthOf(t time.Time) time.Time {
	t = t.In(reportLocation())
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location())
}

// ParseMonth reads YYYY-MM as the start of that month in ReportTimeZone.
func ParseMonth(v string) (time.Time, error) {
	return time.ParseInLocation(MonthLayout, v, reportLocation())
}

// addMonths moves t by n calendar months in ReportTimeZone, clamping to the last day (31 Jan + 1 = 28 Feb).
func addMonths(t time.Time, n int) time.Time {
	t = t.In(reportLocation())
	first := time.Date(t.Year(), t.Month()+time.Month(n), 1, t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), t.Location())
	return first.AddDate(0, 0, min(t.Day(), first.AddDate(0, 1, -1).Day())-1)
}

// subRow is one subscription row with the plan terms captured when it opened.
type subRow struct {
	ID          uuid.UUID
	TenantID    uuid.UUID
	TenantCode  string
	PlanID      uuid.UUID
	PlanName    string
	PlanTier    string
	PlanPrice   decimal.Decimal
	SharePct    decimal.Decimal
	Cycle       string
	CustomPrice *decimal.Decimal
	Status      string
	StartedAt   time.Time
	PeriodStart time.Time
	PeriodEnd   time.Time
	TrialEndsAt *time.Time
	EndedAt     *time.Time
}

// monthlyPrice is the negotiated price when set, else the plan's.
func (s *subRow) monthlyPrice() decimal.Decimal {
	if s.CustomPrice != nil {
		return *s.CustomPrice
	}
	return s.PlanPrice
}

func (s *subRow) cycleMonths() int {
	if s.Cycle == CycleYearly {
		return monthsInYear
	}
	return 1
}

// paidFrom is when this row starts to be charged: its start or the end of its trial.
func (s *subRow) paidFrom() time.Time {
	if s.TrialEndsAt != nil && s.TrialEndsAt.After(s.StartedAt) {
		return *s.TrialEndsAt
	}
	return s.StartedAt
}

func (s *subRow) paidAt(t time.Time) bool {
	return !t.Before(s.paidFrom()) && (s.EndedAt == nil || t.Before(*s.EndedAt))
}

// paidWithin reports whether any part of [from, to) is charged.
func (s *subRow) paidWithin(from, to time.Time) bool {
	start := s.paidFrom()
	return start.Before(to) && (s.EndedAt == nil || (s.EndedAt.After(from) && s.EndedAt.After(start)))
}

// period is the k-th billing period; the stored one is k = 0 and may be shorter than a cycle (trial, or carried over from another cycle).
func (s *subRow) period(k int) (time.Time, time.Time) {
	if k == 0 {
		return s.PeriodStart, s.PeriodEnd
	}
	step := s.cycleMonths()
	if addMonths(s.PeriodStart, step).Equal(s.PeriodEnd) {
		return addMonths(s.PeriodStart, k*step), addMonths(s.PeriodStart, (k+1)*step)
	}
	return addMonths(s.PeriodEnd, (k-1)*step), addMonths(s.PeriodEnd, k*step)
}

// periodAt is the billing period containing t.
func (s *subRow) periodAt(t time.Time) (time.Time, time.Time) {
	for k := 0; ; k++ {
		if start, end := s.period(k); t.Before(end) {
			return start, end
		}
	}
}

type billingPeriod struct{ Start, End time.Time }

// feePeriods lists the charged periods that begin in [from, to); one that began before this row was charged by the row before it.
func (s *subRow) feePeriods(from, to time.Time) []billingPeriod {
	var out []billingPeriod
	for k := 0; ; k++ {
		start, end := s.period(k)
		if !start.Before(to) || (s.EndedAt != nil && !start.Before(*s.EndedAt)) {
			return out
		}
		if !start.Before(from) && !start.Before(s.paidFrom()) {
			out = append(out, billingPeriod{start, end})
		}
	}
}

// InvoiceLine is stored as JSON on the invoice and never recomputed.
type InvoiceLine struct {
	Kind          string           `json:"kind"`
	Description   string           `json:"description"`
	Quantity      *int             `json:"quantity,omitempty"`
	UnitAmountUSD *decimal.Decimal `json:"unit_amount_usd,omitempty"`
	PeriodStart   *time.Time       `json:"period_start,omitempty"`
	PeriodEnd     *time.Time       `json:"period_end,omitempty"`
	RatePct       *decimal.Decimal `json:"rate_pct,omitempty"`
	BaseUSD       *decimal.Decimal `json:"base_usd,omitempty"`
	AmountUSD     decimal.Decimal  `json:"amount_usd"`
}

// planFeeLines charges every period of s that begins in [from, to).
func planFeeLines(s *subRow, from, to time.Time) []InvoiceLine {
	var out []InvoiceLine
	for _, p := range s.feePeriods(from, to) {
		months, unit := s.cycleMonths(), s.monthlyPrice()
		amount := unit.Mul(decimal.NewFromInt(int64(months))).Round(usdPlaces)
		if amount.IsZero() {
			continue
		}
		out = append(out, InvoiceLine{Kind: LinePlanFee, Description: fmt.Sprintf("Gói %s · %d tháng", s.PlanName, months),
			Quantity: &months, UnitAmountUSD: &unit, PeriodStart: &p.Start, PeriodEnd: &p.End, AmountUSD: amount})
	}
	return out
}

// RevenueShare is the share of one tenant's net rebate in one month at one rate.
type RevenueShare struct {
	Month      string          `json:"month"`
	TenantID   uuid.UUID       `json:"tenant_id"`
	TenantCode string          `json:"tenant_code"`
	RatePct    decimal.Decimal `json:"rate_pct"`
	BaseUSD    decimal.Decimal `json:"base_usd"`
	AmountUSD  decimal.Decimal `json:"amount_usd"`
}

var hundred = decimal.NewFromInt(100)

// applyShare fills AmountUSD for the rows of one tenant and month; a month whose net share is negative is charged 0.
func applyShare(rows []RevenueShare) {
	raw, rounded := decimal.Zero, decimal.Zero
	for i := range rows {
		v := rows[i].BaseUSD.Mul(rows[i].RatePct).Div(hundred)
		rows[i].AmountUSD = v.Round(usdPlaces)
		raw, rounded = raw.Add(v), rounded.Add(rows[i].AmountUSD)
	}
	if raw.IsNegative() || rounded.IsNegative() {
		for i := range rows {
			rows[i].AmountUSD = decimal.Zero
		}
	}
}

func revenueShareLines(rows []RevenueShare, month time.Time) []InvoiceLine {
	out := make([]InvoiceLine, 0, len(rows))
	for _, s := range rows {
		out = append(out, InvoiceLine{Kind: LineRevenueShare, Description: "Chia sẻ doanh thu " + month.Format("01/2006"),
			RatePct: &s.RatePct, BaseUSD: &s.BaseUSD, AmountUSD: s.AmountUSD})
	}
	return out
}
