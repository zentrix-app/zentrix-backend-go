//go:build pgintegration

// Runs against a database migrated with migrations/000001_init.up.sql:
//
//	BROKER_PG_TEST_DSN=postgres://... go test -tags pgintegration -race ./internal/service/
package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/testutil"
)

func pgSetup(t *testing.T) (*Processor, *pgxpool.Pool, uuid.UUID, uuid.UUID) {
	dsn := os.Getenv("BROKER_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("BROKER_PG_TEST_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	tenant := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO tenants (id, code, name) VALUES ($1, $2, 'T')`, tenant, tenant.String()[:8]); err != nil {
		t.Fatal(err)
	}
	var uid int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (email) VALUES ($1) RETURNING id`, tenant.String()+"@x").Scan(&uid); err != nil {
		t.Fatal(err)
	}
	tu := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role) VALUES ($1,$2,$3,'exn-hung','F1')`, tu, tenant, uid); err != nil {
		t.Fatal(err)
	}
	return NewProcessor(repository.NewStore(pool), testutil.NewMockPublisher(), nil), pool, tenant, tu
}

func TestPG_ConcurrentUpsertsOnPlaceholder(t *testing.T) {
	p, _, tenant, _ := pgSetup(t)
	ctx := context.Background()
	if _, err := p.IngestTrades(ctx, tenant, []entity.TradeLine{trade("T-1", "777", "5", "USD")}); err != nil {
		t.Fatal(err)
	}
	const n = 20
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = p.account(ctx, tenant, account(fmt.Sprintf("exn-%d", i), "777", "USD"))
		}(i)
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		} else if !errors.Is(err, ErrAccountOwnerConflict) {
			t.Fatal(err)
		}
	}
	if ok != 1 {
		t.Fatalf("accepted %d, want 1", ok)
	}
}

func TestPG_ConcurrentFirstUpserts(t *testing.T) {
	p, _, tenant, _ := pgSetup(t)
	ctx := context.Background()
	const n = 20
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = p.account(ctx, tenant, account(fmt.Sprintf("exn-%d", i), "888", "USD"))
		}(i)
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		} else if !errors.Is(err, ErrAccountOwnerConflict) {
			t.Fatal(err)
		}
	}
	if ok != 1 {
		t.Fatalf("accepted %d, want 1", ok)
	}
}

func TestPG_TradeClaimsNeverUndoArchive(t *testing.T) {
	p, pool, tenant, tu := pgSetup(t)
	ctx := context.Background()
	// Account reported before the member linked: owned by client, no tenant user yet.
	if _, err := pool.Exec(ctx, `UPDATE tenant_users SET external_user_uuid = 'pending' WHERE id = $1`, tu); err != nil {
		t.Fatal(err)
	}
	if err := p.account(ctx, tenant, account("exn-hung", "51234567", "USD")); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE tenant_users SET external_user_uuid = 'exn-hung' WHERE id = $1`, tu); err != nil {
		t.Fatal(err)
	}

	archived := account("exn-hung", "51234567", "USD")
	archived.Status = "ARCHIVED"
	var wg sync.WaitGroup
	errs := make(chan error, 41)
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := p.IngestTrades(ctx, tenant, []entity.TradeLine{trade(fmt.Sprintf("T-%d", i), "51234567", "5", "USD")})
			errs <- err
		}(i)
		if i == 5 {
			wg.Add(1)
			go func() { defer wg.Done(); errs <- p.account(ctx, tenant, archived) }()
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var status string
	var owner *uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT status, tenant_user_id FROM trading_accounts WHERE tenant_id=$1 AND account_number='51234567'`, tenant).Scan(&status, &owner); err != nil {
		t.Fatal(err)
	}
	if status != "ARCHIVED" || owner == nil || *owner != tu {
		t.Fatalf("status=%s owner=%v", status, owner)
	}
}

func TestPG_StatementAndPartners(t *testing.T) {
	p, _, tenant, _ := pgSetup(t)
	ctx := context.Background()
	st := statement([]entity.TradeLine{trade("T-1", "1", "10", "USD")}, nil)
	st.Clients = []entity.ClientUpsert{{ClientID: "exn-hung", IsPartner: true, PartnerCode: "P1"}}
	if _, err := p.ProcessStatement(ctx, tenant, st, entity.StatementSourceUpload); err != nil {
		t.Fatal(err)
	}
	parts, err := p.ListPartners(ctx, tenant)
	if err != nil || len(parts) != 1 || parts[0].TenantUserID == nil {
		t.Fatalf("partners=%+v err=%v", parts, err)
	}
}

func TestPG_AccountLockAllowsFKInserts(t *testing.T) {
	p, pool, tenant, _ := pgSetup(t)
	ctx := context.Background()
	if err := p.account(ctx, tenant, account("exn-hung", "51234567", "USD")); err != nil {
		t.Fatal(err)
	}
	err := p.store.WithinTransaction(ctx, func(ctx context.Context) error {
		acc, err := p.store.FindAccountForUpdate(ctx, tenant, "51234567")
		if err != nil {
			return err
		}
		// The lock a FK check on transactions.trading_account_id takes.
		_, err = pool.Exec(context.Background(), `SELECT 1 FROM trading_accounts WHERE id = $1 FOR KEY SHARE NOWAIT`, acc.ID)
		return err
	})
	if err != nil {
		t.Fatalf("account lock blocks FK inserts: %v", err)
	}
}

func TestPG_StatementHistory(t *testing.T) {
	_, pool, tenant, _ := pgSetup(t)
	ctx := context.Background()
	store := repository.NewStore(pool)

	earliest, done, err := store.StatementHistory(ctx, tenant, "2026-10-01")
	if err != nil || earliest != "" || len(done) != 0 {
		t.Fatalf("empty history: %q %v %v", earliest, done, err)
	}
	for _, rec := range []entity.StatementRecord{
		{StatementDate: "2026-09-20", Status: entity.StatementFailed},
		{StatementDate: "2026-10-02", Status: entity.StatementProcessed},
		{StatementDate: "2026-10-03", Status: entity.StatementPartial},
		{StatementDate: "2026-10-04", Status: entity.StatementFailed},
	} {
		rec.TenantID, rec.Source = tenant, entity.StatementSourcePull
		if err := store.RecordStatement(ctx, &rec); err != nil {
			t.Fatal(err)
		}
	}
	earliest, done, err = store.StatementHistory(ctx, tenant, "2026-10-01")
	if err != nil {
		t.Fatal(err)
	}
	if earliest != "2026-09-20" || len(done) != 2 || !done["2026-10-02"] || !done["2026-10-03"] {
		t.Fatalf("earliest %q done %v", earliest, done)
	}
}
