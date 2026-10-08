package observability

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gofiber/fiber/v2"
)

// Metrics is a dependency-free Prometheus text collector for the service's
// production invariants. Labels are deliberately bounded to avoid cardinality
// growth from user or request identifiers.
type Metrics struct {
	requestsTotal          atomic.Uint64
	requestErrorsTotal     atomic.Uint64
	binanceErrorsTotal     atomic.Uint64
	outboxPending          atomic.Int64
	reconciliationMismatch atomic.Int64

	mu               sync.RWMutex
	requestDurations map[string]*durationBucket
}

type durationBucket struct {
	Count uint64
	Sum   float64
}

func NewMetrics() *Metrics {
	return &Metrics{requestDurations: make(map[string]*durationBucket)}
}

func (m *Metrics) Middleware() fiber.Handler {
	return func(c *fiber.Ctx) error {
		started := time.Now()
		err := c.Next()
		status := c.Response().StatusCode()
		if err != nil {
			status = fiber.StatusInternalServerError
		}

		m.requestsTotal.Add(1)
		if status >= 500 {
			m.requestErrorsTotal.Add(1)
		}

		route := c.Route().Path
		if route == "" {
			route = "unmatched"
		}
		key := fmt.Sprintf("%s|%s|%d", c.Method(), route, status)
		m.mu.Lock()
		bucket := m.requestDurations[key]
		if bucket == nil {
			bucket = &durationBucket{}
			m.requestDurations[key] = bucket
		}
		bucket.Count++
		bucket.Sum += time.Since(started).Seconds()
		m.mu.Unlock()
		return err
	}
}

func (m *Metrics) IncBinanceError()         { m.binanceErrorsTotal.Add(1) }
func (m *Metrics) SetOutboxPending(v int64) { m.outboxPending.Store(v) }
func (m *Metrics) SetReconcileMismatch(v int64) {
	m.reconciliationMismatch.Store(v)
}

// Handler exposes the Prometheus text format without introducing another
// runtime dependency.
func (m *Metrics) Handler(c *fiber.Ctx) error {
	var b strings.Builder
	writeMetric(&b, "auth_svc_http_requests_total", "Total HTTP requests.", m.requestsTotal.Load())
	writeMetric(&b, "auth_svc_http_request_errors_total", "Total HTTP 5xx responses.", m.requestErrorsTotal.Load())
	writeMetric(&b, "auth_svc_binance_errors_total", "Total Binance API errors.", m.binanceErrorsTotal.Load())
	writeGauge(&b, "auth_svc_outbox_pending", "Pending integration outbox events.", m.outboxPending.Load())
	writeGauge(&b, "auth_svc_reconciliation_mismatches", "Open reconciliation mismatches.", m.reconciliationMismatch.Load())

	m.mu.RLock()
	keys := make([]string, 0, len(m.requestDurations))
	for key := range m.requestDurations {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		parts := strings.Split(key, "|")
		value := m.requestDurations[key]
		labels := fmt.Sprintf(`method=%q,route=%q,status=%q`, parts[0], parts[1], parts[2])
		fmt.Fprintf(&b, "auth_svc_http_request_duration_seconds_count{%s} %d\n", labels, value.Count)
		fmt.Fprintf(&b, "auth_svc_http_request_duration_seconds_sum{%s} %f\n", labels, value.Sum)
	}
	m.mu.RUnlock()

	c.Set(fiber.HeaderContentType, "text/plain; version=0.0.4; charset=utf-8")
	return c.SendString(b.String())
}

func writeMetric(b *strings.Builder, name, help string, value uint64) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s counter\n%s %d\n", name, help, name, name, value)
}

func writeGauge(b *strings.Builder, name, help string, value int64) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s gauge\n%s %d\n", name, help, name, name, value)
}
