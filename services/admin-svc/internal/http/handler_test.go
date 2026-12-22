package http

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
)

func ctx(query string) echo.Context {
	return echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/api/v1/admin/x?"+query, nil), httptest.NewRecorder())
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
