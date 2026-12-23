package http

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/services/admin-svc/internal/repository"
)

func ctx(query string) echo.Context {
	c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/api/v1/admin/x?"+query, nil), httptest.NewRecorder())
	adminaccess.Set(c, &adminaccess.Access{Role: adminaccess.RoleSuperAdmin})
	return c
}

func TestFilterParsesQuery(t *testing.T) {
	h := &Handler{now: time.Now}
	f, page, err := h.filter(ctx("tenant_id=7c9e6679-7425-40de-944b-e07fc1f90ae7&status=needs_review&page=3&page_size=20&from=2026-12-01&search=+an+"))
	if err != nil {
		t.Fatal(err)
	}
	if f.TenantID == nil || f.Status != "NEEDS_REVIEW" || page != 3 || f.Limit != 20 || f.Offset != 40 || f.Search != "an" {
		t.Fatalf("filter = %+v page=%d", f, page)
	}
	if got := f.From.Format(time.RFC3339); got != "2026-12-01T00:00:00+07:00" {
		t.Errorf("from = %s, want midnight in the report time zone", got)
	}
}

func TestFilterClampsPaging(t *testing.T) {
	h := &Handler{now: time.Now}
	f, page, err := h.filter(ctx("page=-4&page_size=100000"))
	if err != nil || page != 1 || f.Limit != maxPageSize || f.Offset != 0 {
		t.Fatalf("filter = %+v page=%d err=%v", f, page, err)
	}
}

func TestFilterRejectsBadValues(t *testing.T) {
	h := &Handler{now: time.Now}
	for _, q := range []string{"tenant_id=nope", "from=yesterday", "to=2026-13-01", "page=abc", "page_size=1.5", "latest=yes"} {
		if _, _, err := h.filter(ctx(q)); !errors.Is(err, errBadParam) {
			t.Errorf("%s: err = %v, want errBadParam", q, err)
		}
	}
}

func TestFilterLatest(t *testing.T) {
	h := &Handler{now: time.Now}
	for q, want := range map[string]bool{"": false, "latest=false": false, "latest=true": true, "latest=1": true} {
		if f, _, err := h.filter(ctx(q)); err != nil || f.Latest != want {
			t.Errorf("%q: latest = %v err=%v, want %v", q, f.Latest, err, want)
		}
	}
}

func TestWindowDefaultsAndBounds(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	h := &Handler{now: func() time.Time { return now }}

	f, _, _ := h.filter(ctx(""))
	from, to, err := h.window(f, defaultWindowDays)
	if err != nil || !to.Equal(now) || !from.Equal(now.AddDate(0, 0, -defaultWindowDays)) {
		t.Fatalf("default window = %s..%s err=%v", from, to, err)
	}
	for _, q := range []string{"from=2026-12-10&to=2026-12-01", "from=2024-01-01&to=2026-01-01"} {
		f, _, _ := h.filter(ctx(q))
		if _, _, err := h.window(f, defaultWindowDays); !errors.Is(err, errBadParam) {
			t.Errorf("%s: err = %v, want errBadParam", q, err)
		}
	}
}

func TestFilterAppliesScope(t *testing.T) {
	h := &Handler{now: time.Now}
	mine, other := uuid.New(), uuid.New()
	c := ctx("")
	adminaccess.Set(c, &adminaccess.Access{Role: "OPERATOR", TenantIDs: []uuid.UUID{mine}})
	if f, _, err := h.filter(c); err != nil || len(f.Scope()) != 1 || f.Scope()[0] != mine {
		t.Fatalf("scope = %v err=%v", f.Scope(), err)
	}
	c = ctx("tenant_id=" + other.String())
	adminaccess.Set(c, &adminaccess.Access{Role: "OPERATOR", TenantIDs: []uuid.UUID{mine}})
	if _, _, err := h.filter(c); !errors.Is(err, errScope) {
		t.Fatalf("err = %v, want errScope", err)
	}
	// A route mounted without the access middleware must show nothing
	bare := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/", nil), httptest.NewRecorder())
	if f, _, err := h.filter(bare); err != nil || f.Scope() == nil || len(f.Scope()) != 0 {
		t.Fatalf("scope without access = %v err=%v", f.Scope(), err)
	}
}

func TestValidDecimal(t *testing.T) {
	for v, want := range map[string]bool{"0": true, "490.50": true, "490.500000": true, "1e3": true, "0.001": false, "-1": false, "1e13": false, "1e999999999": false, "1e-999999999": false} {
		if got := validDecimal(decimal.RequireFromString(v)); got != want {
			t.Errorf("%s: %v, want %v", v, got, want)
		}
	}
}

func TestPlanBodyApply(t *testing.T) {
	str := func(s string) *string { return &s }
	price, pct, n := decimal.NewFromInt(10), decimal.RequireFromString("2.5"), int64(5)
	in := repository.PlanInput{}
	ok := planBody{Tier: str("growth"), Name: str(" G "), MonthlyPriceUSD: &price, RevenueSharePct: &pct,
		Limits: repository.Limits{"MEMBERS": &n, "api_calls": nil}, Features: &[]string{"WEBHOOKS", "API_ACCESS", "WEBHOOKS"}}
	if err := ok.apply(&in); err != nil {
		t.Fatal(err)
	}
	if in.Tier != "GROWTH" || in.Name != "G" || len(in.Limits) != 4 || *in.Limits["members"] != 5 || len(in.Features) != 2 {
		t.Fatalf("plan = %+v", in)
	}
	// An empty patch keeps everything
	before := in
	if err := (planBody{}).apply(&in); err != nil || in.Name != before.Name || *in.Limits["members"] != 5 || len(in.Features) != 2 {
		t.Fatalf("empty patch = %+v err=%v", in, err)
	}
	neg, over := decimal.NewFromInt(-1), decimal.NewFromInt(101)
	negLimit := int64(-1)
	for name, b := range map[string]planBody{
		"tier": {Tier: str("GOLD")}, "name": {Name: str(" ")}, "price": {MonthlyPriceUSD: &neg}, "pct": {RevenueSharePct: &over},
		"limit key": {Limits: repository.Limits{"api_calls": &n}}, "limit value": {Limits: repository.Limits{"trades": &negLimit}},
		"feature": {Features: &[]string{"bad code"}},
	} {
		p := before
		if err := b.apply(&p); !errors.Is(err, repository.ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
}
