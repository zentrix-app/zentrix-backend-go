//go:build pgintegration

package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
)

func TestPG_InvariantChecks(t *testing.T) {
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

	metrics := telemetry.NewMetrics("invariant_test")
	m := newInvariantMetricsModule(pool, metrics, logger.NewNopLogger())
	const lastSuccess = "zentrix_invariant_check_last_success_timestamp_seconds"
	series := func() map[string]float64 {
		t.Helper()
		families, err := metrics.Registry().Gather()
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]float64{}
		for _, f := range families {
			for _, s := range f.GetMetric() {
				key := f.GetName()
				if key == lastSuccess {
					key = "last:" + s.GetLabel()[0].GetValue()
				}
				out[key] = s.GetGauge().GetValue()
			}
		}
		return out
	}

	m.collectOnce(ctx)
	before := series()
	for _, c := range invariantChecks {
		if _, ok := before[c.metric]; !ok || before["last:"+c.metric] == 0 {
			t.Errorf("%s did not run: %v", c.metric, before)
		}
	}

	// The poller has just looked at each of these, so updated_at is always fresh.
	payout := func(status string, sent time.Duration) {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO payout_transactions
			(withdrawal_id, tenant_id, tenant_user_id, to_address, receive_amount, tx_hash, status, broadcast_at, updated_at)
			VALUES ($1, $1, $1, '0x0', 1, '', $2, $3, NOW())`, id, status, time.Now().Add(-sent)); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM payout_transactions WHERE withdrawal_id = $1`, id) })
	}
	payout("BROADCAST", 11*time.Minute)
	payout("SIGNING", 11*time.Minute)
	payout("BROADCAST", 9*time.Minute)
	payout("CONFIRMED", 11*time.Minute)
	m.collectOnce(ctx)
	const stuck = "payout_stuck_pending_count"
	if got := series()[stuck] - before[stuck]; got != 2 {
		t.Errorf("stuck payouts = %v, want 2", got)
	}

	// Only the newest ledger row of an account has to match its balance.
	account := func(balance string, ledger ...string) {
		t.Helper()
		id := uuid.New()
		for _, q := range []string{
			`INSERT INTO tenants (id, code, name) VALUES ($1::uuid, $1::uuid::text, 'n')`,
			`WITH u AS (INSERT INTO users (email) VALUES ($1::uuid::text || '@pg.test') RETURNING id)
			 INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role) SELECT $1::uuid, $1, id, $1::uuid::text, 'F0' FROM u`,
		} {
			if _, err := pool.Exec(ctx, q, id); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := pool.Exec(ctx, `INSERT INTO wallet_accounts (id, tenant_id, tenant_user_id, available_balance) VALUES ($1, $1, $1, $2)`, id, balance); err != nil {
			t.Fatal(err)
		}
		for i, after := range ledger {
			if _, err := pool.Exec(ctx, `INSERT INTO wallet_ledgers (tenant_id, wallet_account_id, type, amount, available_before, available_after, pending_before, pending_after, reference_type, reference_id, created_at)
				VALUES ($1, $1, 'ADJUSTMENT', 1, 0, $2, 0, 0, 'ADMIN', $1, $3)`, id, after, time.Now().Add(time.Duration(i-len(ledger))*time.Minute)); err != nil {
				t.Fatal(err)
			}
		}
		t.Cleanup(func() {
			_, _ = pool.Exec(ctx, `DELETE FROM wallet_ledgers WHERE wallet_account_id = $1`, id)
			_, _ = pool.Exec(ctx, `DELETE FROM wallet_accounts WHERE id = $1`, id)
		})
	}
	account("10", "7", "10")
	account("5")
	const mismatch = "reconciliation_mismatch_count"
	m.collectOnce(ctx)
	if got := series()[mismatch] - before[mismatch]; got != 0 {
		t.Errorf("mismatches = %v for balances that match the newest row, want 0", got)
	}
	account("10.000001", "10.000001", "10")
	m.collectOnce(ctx)
	if got := series()[mismatch] - before[mismatch]; got != 1 {
		t.Errorf("mismatches = %v for one account off by 0.000001, want 1", got)
	}

	for _, c := range invariantChecks {
		metrics.SetRawGauge(lastSuccess+`{check="`+c.metric+`"}`, "", 1)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	m.collectOnce(canceled)
	after := series()
	if after["last:"+stuck] != 1 || after[stuck]-before[stuck] != 2 {
		t.Errorf("a failed check must keep its value and its old timestamp: %v", after)
	}
}
