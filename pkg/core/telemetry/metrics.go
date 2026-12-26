package telemetry

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
)

// DurationBuckets are the upper bounds (seconds) of the request latency histogram,
// matching the Prometheus client default buckets.
var DurationBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

// Metrics wraps the official Prometheus registry and collectors for microservices.
type Metrics struct {
	servicePrefix string
	registry      *prometheus.Registry

	httpRequestsTotal      prometheus.Counter
	httpRequestErrorsTotal prometheus.Counter
	httpRequestDurations   *prometheus.HistogramVec

	mu             sync.RWMutex
	customCounters map[string]prometheus.Counter
	customGauges   map[string]prometheus.Gauge
	rawGaugeVecs   map[string]*prometheus.GaugeVec
	rawGauges      map[string]prometheus.Gauge
	counterVecs    map[string]*prometheus.CounterVec
	gaugeVecs      map[string]*prometheus.GaugeVec
	histogramVecs  map[string]*prometheus.HistogramVec

	httpHandler http.Handler
}

// NewMetrics initializes an official Prometheus registry with Go and Process runtime collectors.
func NewMetrics(servicePrefix string) *Metrics {
	cleanPrefix := strings.TrimSuffix(strings.ReplaceAll(servicePrefix, "-", "_"), "_")
	if cleanPrefix == "" {
		cleanPrefix = "app"
	}

	reg := prometheus.NewRegistry()

	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)

	requestsTotal := prometheus.NewCounter(prometheus.CounterOpts{
		Name: cleanPrefix + "_http_requests_total",
		Help: "Total HTTP requests.",
	})

	requestErrorsTotal := prometheus.NewCounter(prometheus.CounterOpts{
		Name: cleanPrefix + "_http_request_errors_total",
		Help: "Total HTTP 5xx responses.",
	})

	requestDurations := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    cleanPrefix + "_http_request_duration_seconds",
		Help:    "HTTP request latency in seconds.",
		Buckets: DurationBuckets,
	}, []string{"method", "route", "status"})

	reg.MustRegister(requestsTotal, requestErrorsTotal, requestDurations)

	promHandler := promhttp.HandlerFor(reg, promhttp.HandlerOpts{})

	return &Metrics{
		servicePrefix:          cleanPrefix,
		registry:               reg,
		httpRequestsTotal:      requestsTotal,
		httpRequestErrorsTotal: requestErrorsTotal,
		httpRequestDurations:   requestDurations,
		customCounters:         make(map[string]prometheus.Counter),
		customGauges:           make(map[string]prometheus.Gauge),
		rawGaugeVecs:           make(map[string]*prometheus.GaugeVec),
		rawGauges:              make(map[string]prometheus.Gauge),
		counterVecs:            make(map[string]*prometheus.CounterVec),
		gaugeVecs:              make(map[string]*prometheus.GaugeVec),
		histogramVecs:          make(map[string]*prometheus.HistogramVec),
		httpHandler:            promHandler,
	}
}

// HTTPHandler returns a standard http.Handler for serving /metrics in net/http environments.
func (m *Metrics) HTTPHandler() http.Handler {
	return m.httpHandler
}

// IsProbe reports whether the request comes from monitoring. Probes run all day, so counting them would
// hide the error rate of real users.
func IsProbe(c echo.Context) bool {
	return c.Path() == "/health" || c.Path() == "/metrics"
}

// Middleware records HTTP request count, error count, and latency of every request except probes.
func (m *Metrics) Middleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if IsProbe(c) {
				return next(c)
			}
			started := time.Now()
			err := next(c)
			duration := time.Since(started).Seconds()

			status := response.StatusFor(c, err)
			m.httpRequestsTotal.Inc()
			if status >= 500 {
				m.httpRequestErrorsTotal.Inc()
			}

			route := c.Path()
			if route == "" {
				route = "unmatched"
			}
			statusStr := strconv.Itoa(status)
			m.httpRequestDurations.WithLabelValues(c.Request().Method, route, statusStr).Observe(duration)

			return err
		}
	}
}

// IncCounter increments a named custom counter with service prefix.
func (m *Metrics) IncCounter(name, help string) {
	m.mu.RLock()
	c, ok := m.customCounters[name]
	m.mu.RUnlock()

	if !ok {
		m.mu.Lock()
		c, ok = m.customCounters[name]
		if !ok {
			c = prometheus.NewCounter(prometheus.CounterOpts{
				Name: m.servicePrefix + "_" + name,
				Help: help,
			})
			_ = m.registry.Register(c)
			m.customCounters[name] = c
		}
		m.mu.Unlock()
	}
	c.Inc()
}

// SetGauge sets a named custom gauge with service prefix.
func (m *Metrics) SetGauge(name, help string, val int64) {
	m.mu.RLock()
	g, ok := m.customGauges[name]
	m.mu.RUnlock()

	if !ok {
		m.mu.Lock()
		g, ok = m.customGauges[name]
		if !ok {
			g = prometheus.NewGauge(prometheus.GaugeOpts{
				Name: m.servicePrefix + "_" + name,
				Help: help,
			})
			_ = m.registry.Register(g)
			m.customGauges[name] = g
		}
		m.mu.Unlock()
	}
	g.Set(float64(val))
}

// SetRawGauge sets an exact metric name (potentially carrying labels such as 'metric{k="v"}').
func (m *Metrics) SetRawGauge(fullName, help string, val int64) {
	baseName, labelNames, labelsMap := parseRawMetric(fullName)

	if len(labelNames) == 0 {
		m.mu.RLock()
		g, ok := m.rawGauges[baseName]
		m.mu.RUnlock()

		if !ok {
			m.mu.Lock()
			g, ok = m.rawGauges[baseName]
			if !ok {
				g = prometheus.NewGauge(prometheus.GaugeOpts{
					Name: baseName,
					Help: help,
				})
				_ = m.registry.Register(g)
				m.rawGauges[baseName] = g
			}
			m.mu.Unlock()
		}
		g.Set(float64(val))
		return
	}

	m.mu.RLock()
	vec, ok := m.rawGaugeVecs[baseName]
	m.mu.RUnlock()

	if !ok {
		m.mu.Lock()
		vec, ok = m.rawGaugeVecs[baseName]
		if !ok {
			vec = prometheus.NewGaugeVec(prometheus.GaugeOpts{
				Name: baseName,
				Help: help,
			}, labelNames)
			_ = m.registry.Register(vec)
			m.rawGaugeVecs[baseName] = vec
		}
		m.mu.Unlock()
	}
	vec.With(labelsMap).Set(float64(val))
}

// Handler outputs metrics using the official Prometheus HTTP handler.
func (m *Metrics) Handler(c echo.Context) error {
	m.httpHandler.ServeHTTP(c.Response(), c.Request())
	return nil
}

// NewCounterVec registers and returns a new CounterVec on the metrics registry.
func (m *Metrics) NewCounterVec(opts prometheus.CounterOpts, labelNames []string) *prometheus.CounterVec {
	vec := prometheus.NewCounterVec(opts, labelNames)
	m.registry.MustRegister(vec)
	return vec
}

// NewGaugeVec registers and returns a new GaugeVec on the metrics registry.
func (m *Metrics) NewGaugeVec(opts prometheus.GaugeOpts, labelNames []string) *prometheus.GaugeVec {
	vec := prometheus.NewGaugeVec(opts, labelNames)
	m.registry.MustRegister(vec)
	return vec
}

// NewHistogramVec registers and returns a new HistogramVec on the metrics registry.
func (m *Metrics) NewHistogramVec(opts prometheus.HistogramOpts, labelNames []string) *prometheus.HistogramVec {
	vec := prometheus.NewHistogramVec(opts, labelNames)
	m.registry.MustRegister(vec)
	return vec
}

// GetOrCreateCounterVec returns an existing CounterVec by opts.Name or registers a new one safely.
func (m *Metrics) GetOrCreateCounterVec(opts prometheus.CounterOpts, labelNames []string) *prometheus.CounterVec {
	m.mu.RLock()
	vec, ok := m.counterVecs[opts.Name]
	m.mu.RUnlock()
	if ok {
		return vec
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if vec, ok = m.counterVecs[opts.Name]; ok {
		return vec
	}
	vec = prometheus.NewCounterVec(opts, labelNames)
	_ = m.registry.Register(vec)
	m.counterVecs[opts.Name] = vec
	return vec
}

// GetOrCreateGaugeVec returns an existing GaugeVec by opts.Name or registers a new one safely.
func (m *Metrics) GetOrCreateGaugeVec(opts prometheus.GaugeOpts, labelNames []string) *prometheus.GaugeVec {
	m.mu.RLock()
	vec, ok := m.gaugeVecs[opts.Name]
	m.mu.RUnlock()
	if ok {
		return vec
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if vec, ok = m.gaugeVecs[opts.Name]; ok {
		return vec
	}
	vec = prometheus.NewGaugeVec(opts, labelNames)
	_ = m.registry.Register(vec)
	m.gaugeVecs[opts.Name] = vec
	return vec
}

// GetOrCreateHistogramVec returns an existing HistogramVec by opts.Name or registers a new one safely.
func (m *Metrics) GetOrCreateHistogramVec(opts prometheus.HistogramOpts, labelNames []string) *prometheus.HistogramVec {
	m.mu.RLock()
	vec, ok := m.histogramVecs[opts.Name]
	m.mu.RUnlock()
	if ok {
		return vec
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if vec, ok = m.histogramVecs[opts.Name]; ok {
		return vec
	}
	vec = prometheus.NewHistogramVec(opts, labelNames)
	_ = m.registry.Register(vec)
	m.histogramVecs[opts.Name] = vec
	return vec
}

// Registry returns the underlying Prometheus registry.
func (m *Metrics) Registry() *prometheus.Registry {
	return m.registry
}

// RegisterCollector registers a custom Prometheus collector onto the registry.
func (m *Metrics) RegisterCollector(c prometheus.Collector) error {
	if m == nil || c == nil {
		return nil
	}
	return m.registry.Register(c)
}

// DBPoolStatsProvider returns a point-in-time pool stats snapshot (matches pgxpool.Stat).
type DBPoolStatsProvider interface {
	AcquiredConns() int32
	IdleConns() int32
	MaxConns() int32
	EmptyAcquireCount() int64
}

// DBPoolCollector exposes pgxpool connection pool metrics matching production-alerts.yml:
// db_pool_connections{service,state}, db_pool_max_connections{service}, db_pool_wait_count_total{service}.
type DBPoolCollector struct {
	service  string
	provider func() DBPoolStatsProvider

	connsDesc *prometheus.Desc
	maxDesc   *prometheus.Desc
	waitDesc  *prometheus.Desc
}

// NewDBPoolCollector creates a Prometheus collector for PostgreSQL pool capacity & wait metrics.
func NewDBPoolCollector(service string, provider func() DBPoolStatsProvider) *DBPoolCollector {
	return &DBPoolCollector{
		service:  service,
		provider: provider,
		connsDesc: prometheus.NewDesc(
			"db_pool_connections",
			"Current PostgreSQL connection pool connections by state.",
			[]string{"service", "state"},
			nil,
		),
		maxDesc: prometheus.NewDesc(
			"db_pool_max_connections",
			"Configured maximum PostgreSQL pool connections.",
			[]string{"service"},
			nil,
		),
		waitDesc: prometheus.NewDesc(
			"db_pool_wait_count_total",
			"Total number of connection acquires that waited for a pool connection.",
			[]string{"service"},
			nil,
		),
	}
}

func (c *DBPoolCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.connsDesc
	ch <- c.maxDesc
	ch <- c.waitDesc
}

func (c *DBPoolCollector) Collect(ch chan<- prometheus.Metric) {
	if c.provider == nil {
		return
	}
	s := c.provider()
	if s == nil {
		return
	}
	ch <- prometheus.MustNewConstMetric(c.connsDesc, prometheus.GaugeValue, float64(s.AcquiredConns()), c.service, "in_use")
	ch <- prometheus.MustNewConstMetric(c.connsDesc, prometheus.GaugeValue, float64(s.IdleConns()), c.service, "idle")
	ch <- prometheus.MustNewConstMetric(c.maxDesc, prometheus.GaugeValue, float64(s.MaxConns()), c.service)
	ch <- prometheus.MustNewConstMetric(c.waitDesc, prometheus.CounterValue, float64(s.EmptyAcquireCount()), c.service)
}

func parseRawMetric(fullName string) (string, []string, prometheus.Labels) {
	base, rawLabels, found := strings.Cut(fullName, "{")
	if !found {
		return strings.TrimSpace(base), nil, nil
	}
	rawLabels = strings.TrimSuffix(strings.TrimSpace(rawLabels), "}")
	if rawLabels == "" {
		return strings.TrimSpace(base), nil, nil
	}

	labels := make(prometheus.Labels)
	var names []string
	parts := strings.Split(rawLabels, ",")
	for _, part := range parts {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"`)
		labels[k] = v
		names = append(names, k)
	}
	sort.Strings(names)
	return strings.TrimSpace(base), names, labels
}
