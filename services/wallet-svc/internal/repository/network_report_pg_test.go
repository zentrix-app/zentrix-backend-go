//go:build pgintegration

package repository

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestPG_NetworkReport(t *testing.T) {
	dsn := os.Getenv("WALLET_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("WALLET_PG_TEST_DSN not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	insert := func(sql string, args ...any) (id uuid.UUID) {
		t.Helper()
		if err := tx.QueryRow(ctx, sql+" RETURNING id", args...).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	newTenant := func() uuid.UUID {
		return insert(`INSERT INTO tenants (code, name) VALUES ($1, 'pg')`, uuid.NewString())
	}
	member := func(tenant uuid.UUID, role, status string, parent *uuid.UUID) (id, account uuid.UUID) {
		t.Helper()
		var user int64
		if err := tx.QueryRow(ctx, `INSERT INTO users (name, email) VALUES ('pg', $1) RETURNING id`, uuid.NewString()+"@pg.test").Scan(&user); err != nil {
			t.Fatal(err)
		}
		id = insert(`INSERT INTO tenant_users (tenant_id, user_id, external_user_uuid, role, status, parent_tenant_user_id) VALUES ($1, $2, $3, $4, $5, $6)`,
			tenant, user, uuid.NewString(), role, status, parent)
		return id, insert(`INSERT INTO trading_accounts (tenant_id, tenant_user_id, account_number) VALUES ($1, $2, $3)`, tenant, id, uuid.NewString())
	}

	to := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	from := to.AddDate(0, 0, -30)
	old := from.AddDate(0, 0, -10)
	var master uuid.UUID // the F0 of what follows
	trade := func(tenant uuid.UUID, owner *uuid.UUID, account uuid.UUID, closed time.Time) {
		t.Helper()
		insert(`INSERT INTO transactions (tenant_id, tenant_user_id, trading_account_id, external_transaction_id, symbol, close_time, received_at, rebate_amount, rebate_usd, f0_tenant_user_id)
			VALUES ($1, $2, $3, $4, 'XAUUSD', $5, $5, 10, 10, $6)`, tenant, owner, account, uuid.NewString(), closed, master)
	}
	recall := func(tenant, owner, account uuid.UUID, amount string, closed, received time.Time) {
		t.Helper()
		insert(`INSERT INTO transactions (tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type, symbol, close_time, received_at, rebate_amount, rebate_usd, f0_tenant_user_id)
			VALUES ($1, $2, $3, $4, 'CLAWBACK', 'XAUUSD', $5, $6, $7, $7, $8)`, tenant, owner, account, uuid.NewString(), closed, received, amount, master)
	}

	tenant := newTenant()
	f0, _ := member(tenant, "F0", "ACTIVE", nil)
	f1, f1Acc := member(tenant, "F1", "ACTIVE", &f0)
	busy, busyAcc := member(tenant, "F2", "ACTIVE", &f1)
	_, byAccountAcc := member(tenant, "F2", "ACTIVE", &f1)
	direct, directAcc := member(tenant, "F2", "ACTIVE", &f0)
	member(tenant, "F2", "ACTIVE", nil) // nobody's yet
	master = f0
	idle, idleAcc := member(tenant, "F2", "ACTIVE", &f1)
	suspended, suspendedAcc := member(tenant, "F2", "SUSPENDED", &f1)

	trade(tenant, &busy, busyAcc, from)
	trade(tenant, &busy, busyAcc, from.AddDate(0, 0, 3))
	trade(tenant, nil, byAccountAcc, from.AddDate(0, 0, 5))
	trade(tenant, &direct, directAcc, to.Add(-time.Second))
	trade(tenant, &idle, idleAcc, old)
	trade(tenant, &idle, idleAcc, to)
	trade(tenant, &f1, f1Acc, from.AddDate(0, 0, 1))
	trade(tenant, &suspended, suspendedAcc, from.AddDate(0, 0, 1))
	// The recall of an old trade counts when it arrives, and makes nobody active.
	recall(tenant, idle, idleAcc, "-2.5", old, from.AddDate(0, 0, 2))
	recall(tenant, busy, busyAcc, "-4", from, from.AddDate(0, 0, 4))
	recall(tenant, busy, busyAcc, "-100", old, from.Add(-time.Second))

	// Another F0 of the same broker.
	master, _ = member(tenant, "F0", "ACTIVE", nil)
	stranger, strangerAcc := member(tenant, "F2", "ACTIVE", &master)
	trade(tenant, &stranger, strangerAcc, from.AddDate(0, 0, 1))
	recall(tenant, stranger, strangerAcc, "-50", from, from.AddDate(0, 0, 1))

	repo := NewTransactionRepository(tx)
	got, err := repo.GetNetworkReport(ctx, f0, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if got.Traders != 4 || got.ActiveTraders != 3 || got.ClawbackAmount.String() != "6.5" {
		t.Errorf("got %+v, want 4 traders, 3 active, 6.5 recalled", got)
	}

	alone, _ := member(newTenant(), "F0", "ACTIVE", nil)
	empty, err := repo.GetNetworkReport(ctx, alone, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if empty.Traders != 0 || empty.ActiveTraders != 0 || !empty.ClawbackAmount.IsZero() {
		t.Errorf("empty tenant got %+v", empty)
	}
}
