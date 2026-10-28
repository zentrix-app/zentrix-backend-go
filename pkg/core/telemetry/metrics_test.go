package telemetry

import (
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v2"
)

func scrape(t *testing.T, app *fiber.App) string {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest("GET", "/metrics", nil))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func TestMetrics_HistogramAndStatus(t *testing.T) {
	m := NewMetrics("wallet-svc")
	app := fiber.New()
	app.Use(m.Middleware())
	app.Get("/metrics", m.Handler)
	app.Get("/missing", func(c *fiber.Ctx) error { return fiber.ErrNotFound })

	if _, err := app.Test(httptest.NewRequest("GET", "/missing", nil)); err != nil {
		t.Fatal(err)
	}
	out := scrape(t, app)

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
	app := fiber.New()
	app.Get("/metrics", m.Handler)
	out := scrape(t, app)

	if strings.Count(out, "# TYPE outbox_pending_messages gauge") != 1 {
		t.Errorf("expected one TYPE line for the family:\n%s", out)
	}
	if !strings.Contains(out, `# HELP outbox_pending_messages line1\nline2`) {
		t.Errorf("help not escaped:\n%s", out)
	}
}

func TestMetrics_ConcurrentRequests(t *testing.T) {
	m := NewMetrics("test-svc")
	app := fiber.New()
	app.Use(m.Middleware())
	app.Get("/users/:id", func(c *fiber.Ctx) error { return c.SendStatus(200) })
	app.Get("/orders/:id", func(c *fiber.Ctx) error { return c.SendStatus(200) })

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
				_, err := app.Test(httptest.NewRequest("GET", path, nil))
				if err != nil {
					t.Errorf("request error: %v", err)
					return
				}
				m.IncCounter("hits", "hits count")
				m.SetGauge("active", "active gauge", int64(id))
			}
		}(w)
	}

	wg.Wait()

	app.Get("/metrics", m.Handler)
	out := scrape(t, app)
	expectedTotal := uint64(workers * iterations)
	if !strings.Contains(out, fmt.Sprintf("test_svc_http_requests_total %d", expectedTotal)) {
		t.Errorf("expected total requests %d in metrics:\n%s", expectedTotal, out)
	}
}
