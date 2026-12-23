//go:build pgintegration

package database

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// migrationPG gives each test its own schema, so schema_migrations of the database under test is not touched.
func migrationPG(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("OUTBOX_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("OUTBOX_PG_TEST_DSN not set")
	}
	ctx := context.Background()
	schema := "mig_" + uuid.NewString()[:8]
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	mustRun(t, pool, "CREATE SCHEMA "+schema)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
		pool.Close()
	})
	return pool
}

func mustRun(t *testing.T, db DBTX, sql string) {
	t.Helper()
	if _, err := db.Exec(context.Background(), sql); err != nil {
		t.Fatalf("%v: %s", err, sql)
	}
}

func migrationFiles(bodies ...string) fstest.MapFS {
	files := fstest.MapFS{}
	for i, body := range bodies {
		files["00000"+string(rune('1'+i))+"_step.up.sql"] = &fstest.MapFile{Data: []byte(body)}
	}
	return files
}

func TestPG_MigrationRetriesWhenTableIsLocked(t *testing.T) {
	pool := migrationPG(t)
	ctx := context.Background()
	mustRun(t, pool, "CREATE TABLE hot (id INT)")
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mustRun(t, tx, "INSERT INTO hot VALUES (1)")
	released := make(chan struct{})
	go func() {
		defer close(released)
		time.Sleep(migrationLockTimeout + time.Second)
		_ = tx.Commit(ctx)
	}()
	err = RunMigrationsFSPool(ctx, pool, migrationFiles("ALTER TABLE hot ADD COLUMN extra INT;"), ".", 991)
	<-released
	if err != nil {
		t.Fatal(err)
	}
	mustRun(t, pool, "SELECT extra FROM hot")
}

func TestPG_NoTransactionMigrationResumes(t *testing.T) {
	pool := migrationPG(t)
	ctx := context.Background()
	mustRun(t, pool, "CREATE TABLE hot (id INT); INSERT INTO hot VALUES (1), (1)")
	files := migrationFiles(
		"ALTER TABLE hot ADD COLUMN extra INT;",
		"-- migrate:no-transaction\nDO $$ BEGIN UPDATE hot SET extra = 1; COMMIT; END $$;",
		"-- migrate:no-transaction\nDROP INDEX CONCURRENTLY IF EXISTS ux_hot;\n-- migrate:next\nCREATE UNIQUE INDEX CONCURRENTLY ux_hot ON hot (id);",
	)
	if err := RunMigrationsFSPool(ctx, pool, files, ".", 992); err == nil || !strings.Contains(err.Error(), "000003") {
		t.Fatalf("want the duplicate rows to fail migration 3, got %v", err)
	}
	var applied, done int
	if err := pool.QueryRow(ctx, "SELECT (SELECT COUNT(*) FROM schema_migrations), (SELECT COUNT(*) FROM hot WHERE extra = 1)").Scan(&applied, &done); err != nil {
		t.Fatal(err)
	}
	if applied != 2 || done != 2 {
		t.Fatalf("applied %d, updated %d", applied, done)
	}
	mustRun(t, pool, "UPDATE hot SET id = 2 WHERE ctid = (SELECT ctid FROM hot LIMIT 1)")
	if err := RunMigrationsFSPool(ctx, pool, files, ".", 992); err != nil {
		t.Fatal(err)
	}
	var valid bool
	if err := pool.QueryRow(ctx, "SELECT indisvalid FROM pg_index WHERE indexrelid = 'ux_hot'::regclass").Scan(&valid); err != nil || !valid {
		t.Fatal(valid, err)
	}
}

// A second runner waiting for its turn must not block the first one's concurrent index build.
func TestPG_ConcurrentRunnersBuildIndex(t *testing.T) {
	pool := migrationPG(t)
	files := migrationFiles(
		"CREATE TABLE hot AS SELECT generate_series(1, 200000) AS id;",
		"-- migrate:no-transaction\nCREATE INDEX CONCURRENTLY ix_hot ON hot (id);",
	)
	var wg sync.WaitGroup
	errs := make([]error, 3)
	for i := range errs {
		wg.Go(func() { errs[i] = RunMigrationsFSPool(context.Background(), pool, files, ".", 993) })
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}
