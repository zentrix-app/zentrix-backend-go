package repository

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func at(v string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", v, reportLocation())
	if err != nil {
		panic(err)
	}
	return t
}

func ptr[T any](v T) *T { return &v }

func num(v string) decimal.Decimal { return decimal.RequireFromString(v) }

func TestAddMonthsClampsToMonthEnd(t *testing.T) {
	for _, tc := range []struct {
		from string
		n    int
		want string
	}{
		{"2026-01-31 10:00", 1, "2026-02-28 10:00"},
		{"2026-01-31 10:00", 2, "2026-03-31 10:00"},
		{"2024-02-29 00:00", 12, "2025-02-28 00:00"},
		{"2026-12-15 00:00", 1, "2027-01-15 00:00"},
		{"2026-01-01 00:00", -1, "2025-12-01 00:00"},
	} {
		if got := addMonths(at(tc.from), tc.n); !got.Equal(at(tc.want)) {
			t.Errorf("%s + %d = %s, want %s", tc.from, tc.n, got, tc.want)
		}
	}
	// 31 Oct 17:00 UTC is already November for operators
	if got := MonthOf(time.Date(2026, 10, 31, 17, 0, 0, 0, time.UTC)); !got.Equal(at("2026-11-01 00:00")) {
		t.Errorf("month of UTC boundary = %s", got)
	}
}

func monthly(start string) *subRow {
	s := at(start)
	return &subRow{ID: uuid.New(), PlanID: uuid.New(), PlanName: "P", PlanPrice: num("100"), Cycle: CycleMonthly, StartedAt: s, PeriodStart: s, PeriodEnd: addMonths(s, 1)}
}

// fees counts the charged months per calendar month over a year from January 2026.
func fees(rows ...*subRow) []int {
	out := make([]int, 12)
	for i := range out {
		from := addMonths(at("2026-01-01 00:00"), i)
		for _, s := range rows {
			for _, l := range planFeeLines(s, from, addMonths(from, 1)) {
				out[i] += *l.Quantity
			}
		}
	}
	return out
}

func wantFees(t *testing.T, what string, got []int, want ...int) {
	t.Helper()
	for len(want) < 12 {
		want = append(want, want[len(want)-1])
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s: fees = %v, want %v", what, got, want)
		}
	}
}

func TestPlanFeePeriods(t *testing.T) {
	wantFees(t, "monthly from the 31st bills once every month", fees(monthly("2026-01-31 10:00")), 1)

	y := monthly("2026-03-10 00:00")
	y.Cycle, y.PeriodEnd = CycleYearly, addMonths(y.StartedAt, 12)
	wantFees(t, "yearly", fees(y), 0, 0, 12, 0)

	trial := monthly("2026-01-10 00:00")
	trial.TrialEndsAt, trial.PeriodEnd = ptr(at("2026-02-20 00:00")), at("2026-02-20 00:00")
	wantFees(t, "trial", fees(trial), 0, 1)

	ended := monthly("2026-01-10 00:00")
	ended.EndedAt = ptr(at("2026-03-10 00:00"))
	wantFees(t, "ended exactly at a period start", fees(ended), 1, 1, 0)
}

func TestChangeKeepsChargedPeriod(t *testing.T) {
	old := monthly("2026-01-10 00:00")
	now := at("2026-03-20 00:00")
	next, err := nextSubscription(old, old.TenantID, SubscriptionInput{PlanID: uuid.New(), Cycle: CycleYearly}, now)
	if err != nil {
		t.Fatal(err)
	}
	next.PlanPrice = num("200")
	old.EndedAt = &now
	if !next.PeriodStart.Equal(at("2026-03-10 00:00")) || !next.PeriodEnd.Equal(at("2026-04-10 00:00")) {
		t.Fatalf("carried period = %s..%s", next.PeriodStart, next.PeriodEnd)
	}
	wantFees(t, "monthly to yearly", fees(old, next), 1, 1, 1, 12, 0)

	// A change exactly at a period start bills that period once, on the new terms
	old = monthly("2026-01-10 00:00")
	now = at("2026-03-10 00:00")
	next, _ = nextSubscription(old, old.TenantID, SubscriptionInput{PlanID: uuid.New(), Cycle: CycleMonthly}, now)
	old.EndedAt, next.PlanPrice = &now, num("200")
	wantFees(t, "change on the boundary", fees(old, next), 1)
	if got := len(next.feePeriods(at("2026-03-01 00:00"), at("2026-04-01 00:00"))); got != 1 {
		t.Errorf("boundary period charged %d times by the new row, want 1", got)
	}
}

func TestNextSubscriptionRules(t *testing.T) {
	now := at("2026-03-20 00:00")
	plan := uuid.New()
	in := SubscriptionInput{PlanID: plan, Cycle: CycleMonthly}
	paying := monthly("2026-01-10 00:00")
	paying.PlanID = plan

	if s, err := nextSubscription(paying, uuid.Nil, in, now); s != nil || err != nil {
		t.Errorf("same terms: %+v %v, want no new row", s, err)
	}
	withTrial := in
	withTrial.TrialEndsAt = ptr(now.Add(time.Hour))
	if _, err := nextSubscription(paying, uuid.Nil, withTrial, now); !errors.Is(err, ErrInvalid) {
		t.Errorf("trial on a paid subscription: err = %v", err)
	}
	past := in
	past.TrialEndsAt = ptr(now)
	if _, err := nextSubscription(nil, uuid.Nil, past, now); !errors.Is(err, ErrInvalid) {
		t.Errorf("trial ending now: err = %v", err)
	}
	fresh, err := nextSubscription(nil, uuid.Nil, withTrial, now)
	if err != nil || fresh.Status != SubTrialing || fresh.paidAt(now) || !fresh.paidAt(now.Add(time.Hour)) {
		t.Fatalf("trial row = %+v %v", fresh, err)
	}
	if s, err := nextSubscription(fresh, uuid.Nil, withTrial, now); s != nil || err != nil {
		t.Errorf("same trial: %+v %v, want no new row", s, err)
	}
	converted, err := nextSubscription(fresh, uuid.Nil, in, now)
	if err != nil || converted == nil || !converted.paidAt(now) || !converted.PeriodStart.Equal(now) {
		t.Errorf("trial to paid = %+v %v", converted, err)
	}
}

func TestApplyShare(t *testing.T) {
	rows := []RevenueShare{{BaseUSD: num("100.10"), RatePct: num("2.5")}, {BaseUSD: num("-10"), RatePct: num("3")}}
	applyShare(rows)
	if !rows[0].AmountUSD.Equal(num("2.5")) || !rows[1].AmountUSD.Equal(num("-0.3")) {
		t.Errorf("amounts = %s %s", rows[0].AmountUSD, rows[1].AmountUSD)
	}
	half := []RevenueShare{{BaseUSD: num("0.5"), RatePct: num("1")}}
	if applyShare(half); !half[0].AmountUSD.Equal(num("0.01")) {
		t.Errorf("half a cent = %s, want 0.01", half[0].AmountUSD)
	}
	negative := []RevenueShare{{BaseUSD: num("100"), RatePct: num("1")}, {BaseUSD: num("-200"), RatePct: num("1")}}
	if applyShare(negative); !negative[0].AmountUSD.IsZero() || !negative[1].AmountUSD.IsZero() {
		t.Errorf("a net negative month must charge 0, got %s %s", negative[0].AmountUSD, negative[1].AmountUSD)
	}
}
