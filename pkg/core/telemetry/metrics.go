package telemetry

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
)

// durationBuckets are the upper bounds (seconds) of the request latency
// histogram, matching the Prometheus client default buckets.
var durationBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

// Metrics is a lightweight, dependency-free Prometheus text format collector.
type Metrics struct {
	servicePrefix      string
	requestsTotal      atomic.Uint64
	requestErrorsTotal atomic.Uint64

	mu               sync.RWMutex
	requestDurations map[string]*durationBucket
	customCounters   map[string]*customMetric
	customGauges     map[string]*customGauge
}

type durationBucket struct {
	mu      sync.Mutex
	Count   uint64
	Sum     float64
	Buckets []uint64 // cumulative counts, one per durationBuckets bound
}

func (b *durationBucket) observe(seconds float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.Count++
	b.Sum += seconds
	for i, le := range durationBuckets {
		if seconds <= le {
			b.Buckets[i]++
		}
	}
}

func (b *durationBucket) snapshot() (count uint64, sum float64, buckets []uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	buckets = make([]uint64, len(b.Buckets))
	copy(buckets, b.Buckets)
	return b.Count, b.Sum, buckets
}

type customMetric struct {
	Help  string
	Value atomic.Uint64
}

type customGauge struct {
	Help  string
	Value atomic.Int64
}

// NewMetrics initializes a metrics collector with a designated service prefix (e.g. "auth_svc")
func NewMetrics(servicePrefix string) *Metrics {
	cleanPrefix := strings.TrimSuffix(strings.ReplaceAll(servicePrefix, "-", "_"), "_")
	if cleanPrefix == "" {
		cleanPrefix = "app"
	}
	return &Metrics{
		servicePrefix:    cleanPrefix,
		requestDurations: make(map[string]*durationBucket),
		customCounters:   make(map[string]*customMetric),
		customGauges:     make(map[string]*customGauge),
	}
}

// Middleware records HTTP request metrics
func (m *Metrics) Middleware() fiber.Handler {
	return func(c *fiber.Ctx) error {
		started := time.Now()
		err := c.Next()
		status := response.StatusFor(c, err)

		m.requestsTotal.Add(1)
		if status >= 500 {
			m.requestErrorsTotal.Add(1)
		}

		route := c.Route().Path
		if route == "" {
			route = "unmatched"
		}
		key := fmt.Sprintf("%s|%s|%d", c.Method(), route, status)
		m.mu.RLock()
		bucket := m.requestDurations[key]
		m.mu.RUnlock()

		if bucket == nil {
			m.mu.Lock()
			bucket = m.requestDurations[key]
			if bucket == nil {
				bucket = &durationBucket{Buckets: make([]uint64, len(durationBuckets))}
				m.requestDurations[key] = bucket
			}
			m.mu.Unlock()
		}
		bucket.observe(time.Since(started).Seconds())
		return err
	}
}

// IncCounter increments a named custom counter
func (m *Metrics) IncCounter(name, help string) {
	m.mu.RLock()
	cm, ok := m.customCounters[name]
	m.mu.RUnlock()

	if !ok {
		m.mu.Lock()
		cm, ok = m.customCounters[name]
		if !ok {
			cm = &customMetric{Help: help}
			m.customCounters[name] = cm
		}
		m.mu.Unlock()
	}
	cm.Value.Add(1)
}

// SetGauge sets a named custom gauge
func (m *Metrics) SetGauge(name, help string, val int64) {
	m.mu.RLock()
	cg, ok := m.customGauges[name]
	m.mu.RUnlock()

	if !ok {
		m.mu.Lock()
		cg, ok = m.customGauges[name]
		if !ok {
			cg = &customGauge{Help: help}
			m.customGauges[name] = cg
		}
		m.mu.Unlock()
	}
	cg.Value.Store(val)
}

// SetRawGauge sets an exact metric name with labels directly without prefixing.
func (m *Metrics) SetRawGauge(fullName, help string, val int64) {
	m.mu.RLock()
	cg, ok := m.customGauges[fullName]
	m.mu.RUnlock()

	if !ok {
		m.mu.Lock()
		cg, ok = m.customGauges[fullName]
		if !ok {
			cg = &customGauge{Help: help}
			m.customGauges[fullName] = cg
		}
		m.mu.Unlock()
	}
	cg.Value.Store(val)
}

// Handler outputs metrics in Prometheus exposition text format
func (m *Metrics) Handler(c *fiber.Ctx) error {
	var b strings.Builder
	writeMetric(&b, fmt.Sprintf("%s_http_requests_total", m.servicePrefix), "Total HTTP requests.", m.requestsTotal.Load())
	writeMetric(&b, fmt.Sprintf("%s_http_request_errors_total", m.servicePrefix), "Total HTTP 5xx responses.", m.requestErrorsTotal.Load())

	// Custom counters
	m.mu.RLock()
	counterNames := make([]string, 0, len(m.customCounters))
	for k := range m.customCounters {
		counterNames = append(counterNames, k)
	}
	sort.Strings(counterNames)
	for _, k := range counterNames {
		cm := m.customCounters[k]
		writeMetric(&b, fmt.Sprintf("%s_%s", m.servicePrefix, k), cm.Help, cm.Value.Load())
	}

	// Custom gauges
	gaugeNames := make([]string, 0, len(m.customGauges))
	for k := range m.customGauges {
		gaugeNames = append(gaugeNames, k)
	}
	sort.Strings(gaugeNames)
	lastRawGauge := ""
	for _, k := range gaugeNames {
		cg := m.customGauges[k]
		if base, _, found := strings.Cut(k, "{"); found {
			if base != lastRawGauge {
				fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s gauge\n", base, escapeHelp(cg.Help), base)
				lastRawGauge = base
			}
			fmt.Fprintf(&b, "%s %d\n", k, cg.Value.Load())
		} else {
			writeGauge(&b, fmt.Sprintf("%s_%s", m.servicePrefix, k), cg.Help, cg.Value.Load())
		}
	}

	// HTTP request durations
	if len(m.requestDurations) > 0 {
		name := m.servicePrefix + "_http_request_duration_seconds"
		fmt.Fprintf(&b, "# HELP %s HTTP request latency in seconds.\n# TYPE %s histogram\n", name, name)
	}
	durationKeys := make([]string, 0, len(m.requestDurations))
	for key := range m.requestDurations {
		durationKeys = append(durationKeys, key)
	}
	sort.Strings(durationKeys)
	for _, key := range durationKeys {
		parts := strings.Split(key, "|")
		value := m.requestDurations[key]
		count, sum, buckets := value.snapshot()
		labels := fmt.Sprintf(`method=%q,route=%q,status=%q`, parts[0], parts[1], parts[2])
		for i, le := range durationBuckets {
			fmt.Fprintf(&b, "%s_http_request_duration_seconds_bucket{%s,le=\"%g\"} %d\n", m.servicePrefix, labels, le, buckets[i])
		}
		fmt.Fprintf(&b, "%s_http_request_duration_seconds_bucket{%s,le=\"+Inf\"} %d\n", m.servicePrefix, labels, count)
		fmt.Fprintf(&b, "%s_http_request_duration_seconds_count{%s} %d\n", m.servicePrefix, labels, count)
		fmt.Fprintf(&b, "%s_http_request_duration_seconds_sum{%s} %f\n", m.servicePrefix, labels, sum)
	}
	m.mu.RUnlock()

	c.Set(fiber.HeaderContentType, "text/plain; version=0.0.4; charset=utf-8")
	return c.SendString(b.String())
}

func writeMetric(b *strings.Builder, name, help string, value uint64) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s counter\n%s %d\n", name, escapeHelp(help), name, name, value)
}

func writeGauge(b *strings.Builder, name, help string, value int64) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s gauge\n%s %d\n", name, escapeHelp(help), name, name, value)
}

// escapeHelp escapes HELP text per the Prometheus text exposition format.
var helpEscaper = strings.NewReplacer(`\`, `\\`, "\n", `\n`)

func escapeHelp(help string) string {
	return helpEscaper.Replace(help)
}
