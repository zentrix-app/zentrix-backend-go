package main

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
)

const (
	invariantScrapeInterval = 30 * time.Second
	invariantQueryTimeout   = 5 * time.Second
)

// invariantMetricsModule exposes the unified Prometheus /metrics handler for the
// monoservice and periodically refreshes database accounting & payout gauges
// required by monitoring/prometheus/production-alerts.yml.
type invariantMetricsModule struct {
	pool    *pgxpool.Pool
	metrics *telemetry.Metrics
	log     logger.Logger

	stopOnce sync.Once
	stopCh   chan struct{}
	wg       sync.WaitGroup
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
		stopCh:  make(chan struct{}),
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
	m.collectOnce(ctx)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		ticker := time.NewTicker(invariantScrapeInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-m.stopCh:
				return
			case <-ticker.C:
				m.collectOnce(ctx)
			}
		}
	}()
	return nil
}

func (m *invariantMetricsModule) Stop(context.Context) error {
	m.stopOnce.Do(func() { close(m.stopCh) })
	m.wg.Wait()
	return nil
}

func (m *invariantMetricsModule) collectOnce(parentCtx context.Context) {
	ctx, cancel := context.WithTimeout(parentCtx, invariantQueryTimeout)
	defer cancel()

	// Negative pending/withdrawn OR negative available without any clawback ledger entry.
	var negativeCount int64
	if err := m.pool.QueryRow(ctx, `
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
		   )
	`).Scan(&negativeCount); err != nil {
		m.logWarn("collect wallet_negative_balances_count failed", err)
	} else {
		m.metrics.SetRawGauge(
			`wallet_negative_balances_count{service="wallet"}`,
			"Count of wallet accounts violating non-negative balance invariants",
			negativeCount,
		)
	}

	// Payouts stuck in SIGNING or BROADCAST for >10 minutes.
	var stuckPayouts int64
	if err := m.pool.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM payout_transactions
		WHERE status IN ('SIGNING', 'BROADCAST')
		  AND updated_at < NOW() - INTERVAL '10 minutes'
	`).Scan(&stuckPayouts); err != nil {
		m.logWarn("collect payout_stuck_pending_count failed", err)
	} else {
		m.metrics.SetRawGauge(
			`payout_stuck_pending_count{service="payout"}`,
			"Count of payout transactions stuck in SIGNING or BROADCAST for >10m",
			stuckPayouts,
		)
	}

	// Withdrawals holding user funds until an admin approves or rejects them.
	var pendingApproval int64
	if err := m.pool.QueryRow(ctx, `SELECT COUNT(*) FROM withdrawals WHERE status = 'PENDING_APPROVAL'`).Scan(&pendingApproval); err != nil {
		m.logWarn("collect withdrawal_pending_approval_count failed", err)
	} else {
		m.metrics.SetRawGauge(
			`withdrawal_pending_approval_count{service="wallet"}`,
			"Count of withdrawals waiting for admin approval",
			pendingApproval,
		)
	}

	// Ledger vs account balance drift + held balance vs held commission + failed withdrawals with unrefunded hold.
	var mismatchCount int64
	if err := m.pool.QueryRow(ctx, `
		WITH latest_ledger AS (
			SELECT DISTINCT ON (wallet_account_id)
				wallet_account_id, available_after, pending_after
			FROM wallet_ledgers
			ORDER BY wallet_account_id, created_at DESC, id DESC
		),
		account_drift AS (
			SELECT COUNT(*) AS cnt
			FROM wallet_accounts wa
			JOIN latest_ledger ll ON ll.wallet_account_id = wa.id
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
		SELECT (SELECT cnt FROM account_drift) + (SELECT cnt FROM held_drift) + (SELECT cnt FROM unrefunded_failed)
	`).Scan(&mismatchCount); err != nil {
		m.logWarn("collect reconciliation_mismatch_count failed", err)
	} else {
		m.metrics.SetRawGauge(
			`reconciliation_mismatch_count{service="wallet"}`,
			"Count of ledger/account balance drifts, held balances that differ from held commission, or unrefunded failed withdrawals",
			mismatchCount,
		)
	}
}

func (m *invariantMetricsModule) logWarn(msg string, err error) {
	if m.log != nil {
		m.log.Warn(msg, logger.Error(err))
	}
}
