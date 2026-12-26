package main

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
)

const (
	invariantScrapeInterval = 30 * time.Second
	// Each check has its own limit, so one slow query cannot starve the others.
	invariantQueryTimeout = 15 * time.Second
)

type invariantCheck struct {
	metric  string
	service string
	help    string
	query   string
}

// invariantChecks each return one count; a failed check keeps its last value, which its success timestamp exposes.
var invariantChecks = []invariantCheck{
	{
		// Negative pending/withdrawn OR negative available without any clawback ledger entry.
		metric:  "wallet_negative_balances_count",
		service: "wallet",
		help:    "Count of wallet accounts violating non-negative balance invariants",
		query: `
SELECT COUNT(*)
FROM wallet_accounts wa
WHERE wa.pending_balance < 0
   OR wa.total_withdrawn < 0
   OR (
	   wa.available_balance < 0
	   AND NOT EXISTS (
		   SELECT 1 FROM wallet_ledgers wl
		   WHERE wl.wallet_account_id = wa.id AND wl.type = 'CLAWBACK'
	   )
   )`,
	},
	{
		// By broadcast_at: the poller refreshes updated_at on every look at an unconfirmed payout.
		metric:  "payout_stuck_pending_count",
		service: "payout",
		help:    "Count of payout transactions in SIGNING or BROADCAST for >10m",
		query: `
SELECT COUNT(*)
FROM payout_transactions
WHERE status IN ('SIGNING', 'BROADCAST')
  AND broadcast_at < NOW() - INTERVAL '10 minutes'`,
	},
	{
		// Withdrawals holding user funds until an admin approves or rejects them.
		metric:  "withdrawal_pending_approval_count",
		service: "wallet",
		help:    "Count of withdrawals waiting for admin approval",
		query:   `SELECT COUNT(*) FROM withdrawals WHERE status = 'PENDING_APPROVAL'`,
	},
	{
		// Ledger vs account balance drift + held balance vs held commission + failed withdrawals with unrefunded hold.
		metric:  "reconciliation_mismatch_count",
		service: "wallet",
		help:    "Count of ledger/account balance drifts, held balances that differ from held commission, or unrefunded failed withdrawals",
		query: `
-- One index lookup per account (ix_wallet_ledgers_wallet_time), so the cost does not grow with the ledger.
WITH account_drift AS (
	SELECT COUNT(*) AS cnt
	FROM wallet_accounts wa
	CROSS JOIN LATERAL (
		SELECT available_after, pending_after
		FROM wallet_ledgers
		WHERE wallet_account_id = wa.id
		ORDER BY created_at DESC, id DESC
		LIMIT 1
	) ll
	WHERE wa.available_balance <> ll.available_after
	   OR wa.pending_balance <> ll.pending_after
),
held_commission AS (
	SELECT tenant_id, beneficiary_tenant_user_id, SUM(commission_amount) AS amount
	FROM commission_transactions
	WHERE held
	GROUP BY tenant_id, beneficiary_tenant_user_id
),
-- Not from held_after: the previous server version leaves it at 0 while both run during a deploy.
held_drift AS (
	SELECT COUNT(*) AS cnt
	FROM (SELECT * FROM wallet_accounts WHERE held_balance <> 0) wa
	FULL JOIN held_commission h ON h.tenant_id = wa.tenant_id AND h.beneficiary_tenant_user_id = wa.tenant_user_id
	WHERE COALESCE(wa.held_balance, 0) <> COALESCE(h.amount, 0)
),
unrefunded_failed AS (
	SELECT COUNT(*) AS cnt
	FROM withdrawals w
	WHERE w.status = 'FAILED'
	  AND EXISTS (
		  SELECT 1 FROM wallet_ledgers wl
		  WHERE wl.reference_type = 'WITHDRAWAL' AND wl.reference_id = w.id AND wl.type = 'WITHDRAW_HOLD'
	  )
	  AND NOT EXISTS (
		  SELECT 1 FROM wallet_ledgers wl
		  WHERE wl.reference_type = 'WITHDRAWAL' AND wl.reference_id = w.id AND wl.type = 'WITHDRAW_REFUND'
	  )
)
SELECT (SELECT cnt FROM account_drift) + (SELECT cnt FROM held_drift) + (SELECT cnt FROM unrefunded_failed)`,
	},
}

// invariantMetricsModule exposes the unified Prometheus /metrics handler for the
// monoservice and periodically refreshes database accounting & payout gauges
// required by monitoring/prometheus/production-alerts.yml.
type invariantMetricsModule struct {
	pool    *pgxpool.Pool
	metrics *telemetry.Metrics
	log     logger.Logger

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func newInvariantMetricsModule(pool *pgxpool.Pool, metrics *telemetry.Metrics, log logger.Logger) *invariantMetricsModule {
	if pool != nil && metrics != nil {
		_ = metrics.RegisterCollector(telemetry.NewDBPoolCollector("zentrix-server", func() telemetry.DBPoolStatsProvider {
			return pool.Stat()
		}))
	}
	return &invariantMetricsModule{
		pool:    pool,
		metrics: metrics,
		log:     log,
	}
}

func (m *invariantMetricsModule) Name() string { return "metrics-gateway" }

func (m *invariantMetricsModule) Mount(e *echo.Echo) {
	if m.metrics != nil {
		e.GET("/metrics", m.metrics.Handler)
	}
}

func (m *invariantMetricsModule) Start(ctx context.Context) error {
	if m.pool == nil || m.metrics == nil {
		return nil
	}
	// Counts from the start, so a check that never succeeds goes stale too.
	for _, check := range invariantChecks {
		m.markSuccess(check)
	}
	ctx, m.cancel = context.WithCancel(ctx)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		ticker := time.NewTicker(invariantScrapeInterval)
		defer ticker.Stop()
		for {
			m.collectOnce(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return nil
}

func (m *invariantMetricsModule) Stop(context.Context) error {
	if m.cancel != nil {
		m.cancel()
	}
	m.wg.Wait()
	return nil
}

func (m *invariantMetricsModule) collectOnce(ctx context.Context) {
	for _, check := range invariantChecks {
		count, err := m.count(ctx, check.query)
		if err != nil {
			if ctx.Err() == nil && m.log != nil {
				m.log.Warn("invariant check failed, keeping the previous result", logger.String("check", check.metric), logger.Error(err))
			}
			continue
		}
		m.metrics.SetRawGauge(fmt.Sprintf("%s{service=%q}", check.metric, check.service), check.help, count)
		m.markSuccess(check)
	}
}

func (m *invariantMetricsModule) count(ctx context.Context, query string) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, invariantQueryTimeout)
	defer cancel()
	var n int64
	err := m.pool.QueryRow(ctx, query).Scan(&n)
	return n, err
}

func (m *invariantMetricsModule) markSuccess(check invariantCheck) {
	m.metrics.SetRawGauge(
		fmt.Sprintf("zentrix_invariant_check_last_success_timestamp_seconds{check=%q}", check.metric),
		"When each accounting check last finished, or when the server started.",
		time.Now().Unix(),
	)
}
