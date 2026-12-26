package main

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	adminModule "github.com/zentrix-app/zentrix-backend-go/services/admin-svc/module"
)

const (
	// businessInterval is longer than the invariant scrape because the checks read days of trades.
	businessInterval = 5 * time.Minute
	businessTimeout  = 2 * time.Minute

	// An account is spiking when its last hour is above both limits; the average covers the 30 days before that hour.
	spikeMinLots = 50
	spikeFactor  = 10
	spikeHours   = 30 * 24
)

const queryVolumeSpikes = `
SELECT t.code, ta.account_number, h.lots::float8
FROM (
  SELECT trading_account_id, tenant_id, SUM(lots) AS lots FROM transactions
  WHERE type = 'TRADE' AND close_time > $1::timestamptz - INTERVAL '1 hour' AND close_time <= $1
  GROUP BY 1, 2 HAVING SUM(lots) > $2) h
JOIN trading_accounts ta ON ta.id = h.trading_account_id
JOIN tenants t ON t.id = h.tenant_id
CROSS JOIN LATERAL (
  SELECT COALESCE(SUM(x.lots), 0) / $4::int AS hourly FROM transactions x
  WHERE x.trading_account_id = h.trading_account_id AND x.type = 'TRADE'
    AND x.close_time > $1::timestamptz - make_interval(hours => $4::int + 1) AND x.close_time <= $1::timestamptz - INTERVAL '1 hour') b
WHERE h.lots > b.hourly * $3::int
ORDER BY h.lots DESC`

var (
	noticesDesc = prometheus.NewDesc("zentrix_admin_notices", "Live admin warnings by kind, level and broker; tenant is empty for the platform.",
		[]string{"kind", "level", "tenant"}, nil)
	vaultDesc = prometheus.NewDesc("zentrix_vault_available_usdt", "USDT the payout vault can pay now; absent while it cannot be read.", nil, nil)
	spikeDesc = prometheus.NewDesc("zentrix_account_volume_spike_lots", "Last-hour lots of trading accounts far above their 30-day hourly average.",
		[]string{"tenant", "account"}, nil)
	checkedDesc = prometheus.NewDesc("zentrix_business_checks_last_success_timestamp_seconds", "When the business checks last finished, or when the server started.",
		nil, nil)
)

// businessMetricsModule runs the admin notices and the volume check in the background. It serves the last complete
// result as one snapshot, so a warning that has cleared leaves no stale series behind.
type businessMetricsModule struct {
	pool    *pgxpool.Pool
	notices func(context.Context) ([]adminModule.NoticeCount, error)
	vault   func(context.Context) (decimal.Decimal, error)
	log     logger.Logger

	mu       sync.Mutex
	snapshot []prometheus.Metric

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func newBusinessMetricsModule(pool *pgxpool.Pool, metrics *telemetry.Metrics, notices func(context.Context) ([]adminModule.NoticeCount, error),
	vault func(context.Context) (decimal.Decimal, error), log logger.Logger) (*businessMetricsModule, error) {
	m := &businessMetricsModule{pool: pool, notices: notices, vault: vault, log: log}
	m.snapshot = []prometheus.Metric{gauge(checkedDesc, float64(time.Now().Unix()))}
	return m, metrics.RegisterCollector(m)
}

func gauge(desc *prometheus.Desc, v float64, labels ...string) prometheus.Metric {
	return prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, v, labels...)
}

func (m *businessMetricsModule) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{noticesDesc, vaultDesc, spikeDesc, checkedDesc} {
		ch <- d
	}
}

func (m *businessMetricsModule) Collect(ch chan<- prometheus.Metric) {
	m.mu.Lock()
	snapshot := m.snapshot
	m.mu.Unlock()
	for _, v := range snapshot {
		ch <- v
	}
}

func (m *businessMetricsModule) Name() string { return "business-metrics" }

func (m *businessMetricsModule) Mount(*echo.Echo) {}

func (m *businessMetricsModule) Start(ctx context.Context) error {
	ctx, m.cancel = context.WithCancel(ctx)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		ticker := time.NewTicker(businessInterval)
		defer ticker.Stop()
		for {
			if err := m.collectOnce(ctx, time.Now()); err != nil && ctx.Err() == nil {
				m.log.Warn("business checks failed, keeping the previous result", logger.Error(err))
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return nil
}

func (m *businessMetricsModule) Stop(context.Context) error {
	if m.cancel != nil {
		m.cancel()
	}
	m.wg.Wait()
	return nil
}

func (m *businessMetricsModule) collectOnce(ctx context.Context, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, businessTimeout)
	defer cancel()
	var next []prometheus.Metric
	notices, err := m.notices(ctx)
	if err != nil {
		return err
	}
	for _, n := range notices {
		next = append(next, gauge(noticesDesc, float64(n.Count), n.Kind, n.Level, n.TenantCode))
	}
	rows, err := m.pool.Query(ctx, queryVolumeSpikes, now, spikeMinLots, spikeFactor, spikeHours)
	if err != nil {
		return err
	}
	var tenant, account string
	var lots float64
	if _, err := pgx.ForEachRow(rows, []any{&tenant, &account, &lots}, func() error {
		next = append(next, gauge(spikeDesc, lots, tenant, account))
		return nil
	}); err != nil {
		return err
	}
	if usdt, err := m.vault(ctx); err != nil {
		m.log.Warn("read vault balance for metrics failed", logger.Error(err))
	} else {
		next = append(next, gauge(vaultDesc, usdt.InexactFloat64()))
	}
	next = append(next, gauge(checkedDesc, float64(now.Unix())))
	m.mu.Lock()
	m.snapshot = next
	m.mu.Unlock()
	return nil
}
