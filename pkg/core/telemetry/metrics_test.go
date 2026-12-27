package telemetry

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/prometheus/client_golang/prometheus"
)

func scrape(t *testing.T, e *echo.Echo) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	resp := rec.Result()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func TestMetrics_HistogramAndStatus(t *testing.T) {
	m := NewMetrics("wallet-svc")
	e := echo.New()
	e.Use(m.Middleware())
	e.GET("/metrics", m.Handler)
	e.GET("/missing", func(c echo.Context) error { return echo.ErrNotFound })

	req := httptest.NewRequest(http.MethodGet, "/missing", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	out := scrape(t, e)

	for _, want := range []string{
		"# TYPE wallet_svc_http_request_duration_seconds histogram",
		`wallet_svc_http_request_duration_seconds_bucket{method="GET",route="/missing",status="404",le="+Inf"} 1`,
		`wallet_svc_http_request_duration_seconds_count{method="GET",route="/missing",status="404"} 1`,
		"wallet_svc_http_request_errors_total 0",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestMetrics_RawGaugeHasTypeAndEscapedHelp(t *testing.T) {
	m := NewMetrics("svc")
	m.SetRawGauge(`outbox_pending_messages{service="a"}`, "line1\nline2", 3)
	m.SetRawGauge(`outbox_pending_messages{service="b"}`, "line1\nline2", 4)
	e := echo.New()
	e.GET("/metrics", m.Handler)
	out := scrape(t, e)

	if strings.Count(out, "# TYPE outbox_pending_messages gauge") != 1 {
		t.Errorf("expected one TYPE line for the family:\n%s", out)
	}
	if !strings.Contains(out, `# HELP outbox_pending_messages line1\nline2`) {
		t.Errorf("help not escaped:\n%s", out)
	}
}

func TestMetrics_ConcurrentRequests(t *testing.T) {
	m := NewMetrics("test-svc")
	e := echo.New()
	e.Use(m.Middleware())
	e.GET("/users/:id", func(c echo.Context) error { return c.NoContent(http.StatusOK) })
	e.GET("/orders/:id", func(c echo.Context) error { return c.NoContent(http.StatusOK) })

	var wg sync.WaitGroup
	workers := 20
	iterations := 50

	for w := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			path := fmt.Sprintf("/users/%d", id)
			if id%2 == 0 {
				path = fmt.Sprintf("/orders/%d", id)
			}
			for range iterations {
				req := httptest.NewRequest(http.MethodGet, path, nil)
				rec := httptest.NewRecorder()
				e.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Errorf("request error: status %d", rec.Code)
					return
				}
				m.IncCounter("hits", "hits count")
				m.SetGauge("active", "active gauge", int64(id))
			}
		}(w)
	}

	wg.Wait()

	e.GET("/metrics", m.Handler)
	out := scrape(t, e)
	expectedTotal := uint64(workers * iterations)
	if !strings.Contains(out, fmt.Sprintf("test_svc_http_requests_total %d", expectedTotal)) {
		t.Errorf("expected total requests %d in metrics:\n%s", expectedTotal, out)
	}
}

func TestMetrics_IncludesGoRuntimeMetrics(t *testing.T) {
	m := NewMetrics("wallet")
	e := echo.New()
	e.GET("/metrics", m.Handler)
	out := scrape(t, e)

	// Official Prometheus Go collector includes go_goroutines
	if !strings.Contains(out, "go_goroutines") {
		t.Errorf("expected go_goroutines in metrics output:\n%s", out)
	}
}

func TestMetrics_CustomVectors(t *testing.T) {
	m := NewMetrics("auth")
	counterVec := m.NewCounterVec(prometheus.CounterOpts{
		Name: "auth_logins_total",
		Help: "Total logins",
	}, []string{"provider", "status"})

	counterVec.WithLabelValues("google", "success").Inc()
	counterVec.WithLabelValues("email", "failed").Add(2)

	gaugeVec := m.NewGaugeVec(prometheus.GaugeOpts{
		Name: "auth_active_sessions",
		Help: "Active user sessions",
	}, []string{"tenant"})
	gaugeVec.WithLabelValues("tenant-1").Set(42)

	histVec := m.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "auth_token_duration_seconds",
		Help:    "Token signing duration",
		Buckets: []float64{0.001, 0.005, 0.01},
	}, []string{"algo"})
	histVec.WithLabelValues("RS256").Observe(0.002)

	e := echo.New()
	e.GET("/metrics", m.Handler)
	out := scrape(t, e)

	if !strings.Contains(out, `auth_logins_total{provider="google",status="success"} 1`) {
		t.Errorf("missing custom counter in output:\n%s", out)
	}
	if !strings.Contains(out, `auth_logins_total{provider="email",status="failed"} 2`) {
		t.Errorf("missing custom counter in output:\n%s", out)
	}
	if !strings.Contains(out, `auth_active_sessions{tenant="tenant-1"} 42`) {
		t.Errorf("missing custom gauge in output:\n%s", out)
	}
	if !strings.Contains(out, `auth_token_duration_seconds_bucket{algo="RS256",le="0.005"} 1`) {
		t.Errorf("missing custom histogram bucket in output:\n%s", out)
	}
}

func TestMetrics_HTTPHandler(t *testing.T) {
	m := NewMetrics("broker")
	m.IncCounter("orders_total", "Total orders")

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	m.HTTPHandler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "broker_orders_total 1") {
		t.Fatalf("expected broker_orders_total in output:\n%s", body)
	}
}

type fakePoolStats struct {
	acquired int32
	idle     int32
	max      int32
	waits    int64
}

func (f fakePoolStats) AcquiredConns() int32     { return f.acquired }
func (f fakePoolStats) IdleConns() int32         { return f.idle }
func (f fakePoolStats) MaxConns() int32          { return f.max }
func (f fakePoolStats) EmptyAcquireCount() int64 { return f.waits }

func TestMetrics_DBPoolCollector(t *testing.T) {
	m := NewMetrics("zentrix_server")
	if err := m.RegisterCollector(NewDBPoolCollector("zentrix-server", func() DBPoolStatsProvider {
		return fakePoolStats{acquired: 12, idle: 8, max: 150, waits: 3}
	})); err != nil {
		t.Fatalf("RegisterCollector: %v", err)
	}

	e := echo.New()
	e.GET("/metrics", m.Handler)
	out := scrape(t, e)

	for _, want := range []string{
		`db_pool_connections{service="zentrix-server",state="in_use"} 12`,
		`db_pool_connections{service="zentrix-server",state="idle"} 8`,
		`db_pool_max_connections{service="zentrix-server"} 150`,
		`db_pool_wait_count_total{service="zentrix-server"} 3`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in metrics output:\n%s", want, out)
		}
	}
}

func TestMetrics_ProbesAreNotCounted(t *testing.T) {
	m := NewMetrics("svc")
	e := echo.New()
	e.Use(m.Middleware())
	e.GET("/metrics", m.Handler)
	e.GET("/health", func(c echo.Context) error { return c.NoContent(http.StatusServiceUnavailable) })
	e.GET("/wallet", func(c echo.Context) error { return c.NoContent(http.StatusOK) })
	for _, path := range []string{"/health", "/metrics", "/wallet"} {
		e.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil))
	}
	out := scrape(t, e)
	if !strings.Contains(out, "svc_http_requests_total 1\n") || !strings.Contains(out, "svc_http_request_errors_total 0\n") || strings.Contains(out, `route="/health"`) {
		t.Errorf("probes were counted:\n%s", out)
	}
}
