//go:build pgintegration

package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	adminModule "github.com/zentrix-app/zentrix-backend-go/services/admin-svc/module"
)

// The real notices of admin-svc carry the fee checks: a trade whose shares miss a part of the rebate becomes a series.
func TestPG_SplitMismatchBecomesAMetric(t *testing.T) {
	dsn := os.Getenv("SERVER_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("SERVER_PG_TEST_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	fullServer(t, pool) // sets the environment the module reads
	admin, err := adminModule.New(adminModule.WithDatabase(pool), adminModule.WithLogger(logger.NewNopLogger()))
	if err != nil {
		t.Fatal(err)
	}
	tenant, account := uuid.New(), uuid.New()
	code := "s" + tenant.String()[:12]
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO tenants (id, code, name) VALUES ($1, $2, 'n')`, []any{tenant, code}},
		{`INSERT INTO trading_accounts (id, tenant_id, account_number) VALUES ($1, $2, 'a')`, []any{account, tenant}},
		{`INSERT INTO transactions (tenant_id, trading_account_id, external_transaction_id, symbol, lots, close_time, rebate_amount, rebate_usd, platform_fee_usd, platform_fee_held, status)
			VALUES ($1, $2, 'T', 'EURUSD', 1, NOW(), 5, 5, 5, TRUE, 'PROCESSED')`, []any{tenant, account}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM transactions WHERE tenant_id = $1`, tenant)
	})
	metrics := telemetry.NewMetrics("split_test")
	m, err := newBusinessMetricsModule(pool, metrics, admin.NoticeCounts, func(context.Context) (decimal.Decimal, error) { return decimal.Zero, nil }, logger.NewNopLogger())
	if err != nil {
		t.Fatal(err)
	}
	reported := func() bool {
		t.Helper()
		if err := m.collectOnce(ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
		families, err := metrics.Registry().Gather()
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range families {
			for _, s := range f.GetMetric() {
				labels := map[string]string{}
				for _, l := range s.GetLabel() {
					labels[l.GetName()] = l.GetValue()
				}
				if f.GetName() == "zentrix_admin_notices" && labels["kind"] == "split" && labels["tenant"] == code {
					return true
				}
			}
		}
		return false
	}
	if reported() {
		t.Error("a trade the fee takes whole is reported")
	}
	if _, err := pool.Exec(ctx, `UPDATE transactions SET platform_fee_usd = 4 WHERE tenant_id = $1`, tenant); err != nil {
		t.Fatal(err)
	}
	if !reported() {
		t.Error("a trade that misses 1 USD is not reported")
	}
}

func TestPG_VolumeSpikeNeedsBothLimitsAndClears(t *testing.T) {
	dsn := os.Getenv("SERVER_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("SERVER_PG_TEST_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	// A past hour of its own keeps trades of other tests out
	now := time.Date(2015, 6, 10, 12, 0, 0, 0, time.UTC).Add(time.Duration(time.Now().UnixNano() % int64(1000*24*time.Hour)))
	tenant := uuid.New()
	code := "v" + tenant.String()[:12]
	exec(`INSERT INTO tenants (id, code, name) VALUES ($1, $2, 'n')`, tenant, code)
	trade := func(account uuid.UUID, lots string, ago time.Duration) {
		t.Helper()
		exec(`INSERT INTO transactions (tenant_id, trading_account_id, external_transaction_id, symbol, lots, close_time, rebate_amount, rebate_usd, status)
			VALUES ($1, $2, $3, 'EURUSD', $4, $5, 0, 0, 'PROCESSED')`, tenant, account, uuid.NewString(), lots, now.Add(-ago))
	}
	for name, a := range map[string]struct{ history, lastHour string }{
		"spike":  {"3600", "50.01"}, // average 5 lots an hour
		"small":  {"0", "50"},
		"steady": {"3672", "51"}, // exactly 10 times the average
		"new":    {"0", "60"},
	} {
		id := uuid.New()
		exec(`INSERT INTO trading_accounts (id, tenant_id, account_number) VALUES ($1, $2, $3)`, id, tenant, name)
		trade(id, a.history, 10*24*time.Hour)
		trade(id, "100000", 40*24*time.Hour) // outside the 30 days
		trade(id, a.lastHour, 30*time.Minute)
	}

	metrics := telemetry.NewMetrics("business_test")
	var failing error
	vault := decimal.NewFromInt(4999)
	m, err := newBusinessMetricsModule(pool, metrics, func(context.Context) ([]adminModule.NoticeCount, error) {
		return []adminModule.NoticeCount{{Kind: "silent", Level: "warn", TenantCode: code, Count: 1}}, failing
	}, func(context.Context) (decimal.Decimal, error) { return vault, nil }, logger.NewNopLogger())
	if err != nil {
		t.Fatal(err)
	}
	series := func(at time.Time) map[string]float64 {
		t.Helper()
		if err := m.collectOnce(ctx, at); (err != nil) != (failing != nil) {
			t.Fatal(err)
		}
		families, err := metrics.Registry().Gather()
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]float64{}
		for _, f := range families {
			if !strings.HasPrefix(f.GetName(), "zentrix_") {
				continue
			}
			for _, s := range f.GetMetric() {
				key := f.GetName()
				for _, l := range s.GetLabel() {
					if l.GetName() == "account" || l.GetName() == "kind" {
						key += ":" + l.GetValue()
					}
				}
				out[key] = s.GetGauge().GetValue()
			}
		}
		return out
	}
	const spikes = "zentrix_account_volume_spike_lots:"
	got := series(now)
	if got[spikes+"spike"] != 50.01 || got[spikes+"new"] != 60 || got["zentrix_vault_available_usdt"] != 4999 || got["zentrix_admin_notices:silent"] != 1 || len(got) != 5 {
		t.Errorf("series = %v", got)
	}
	// A failed run keeps the last result, but its age shows
	failing = errors.New("db down")
	if again := series(now.Add(time.Hour)); len(again) != 5 || again["zentrix_business_checks_last_success_timestamp_seconds"] != float64(now.Unix()) {
		t.Errorf("after a failure = %v", again)
	}
	failing = nil
	if later := series(now.Add(2 * time.Hour)); len(later) != 3 {
		t.Errorf("cleared spikes are still reported: %v", later)
	}
}
