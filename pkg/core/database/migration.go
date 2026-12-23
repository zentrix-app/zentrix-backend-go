package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
)

var migrationNamePattern = regexp.MustCompile(`^([0-9]{6})_([a-z0-9][a-z0-9_]*)\.up\.sql$`)

const (
	// noTransactionDirective, as the first line of a file, runs its statements outside a transaction: for
	// CREATE INDEX CONCURRENTLY and for DO blocks that COMMIT per batch. Such a file must be safe to run again.
	noTransactionDirective = "-- migrate:no-transaction"
	// nextStatementDirective, on its own line, separates the statements of a no-transaction file.
	nextStatementDirective = "\n-- migrate:next\n"

	// migrationLockTimeout bounds how long requests queue behind a waiting ALTER. It must stay above
	// deadlock_timeout (1s by default), otherwise an autovacuum on the table is never cancelled for us.
	migrationLockTimeout = 2 * time.Second
	migrationMaxAttempts = 30
	migrationMaxBackoff  = 5 * time.Second
)

// MigrationItem holds details for an individual SQL migration
type MigrationItem struct {
	Version  int64
	Name     string
	SQL      string
	Checksum string
}

// RunMigrationsFS applies versioned, checksummed SQL migrations embedded in an fs.FS
func RunMigrationsFS(ctx context.Context, db *sql.DB, files fs.FS, sqlDir string, advisoryLockKey int64) error {
	if db == nil {
		return errors.New("migration: nil database")
	}

	migrations, err := LoadMigrations(files, sqlDir)
	if err != nil {
		return err
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("migration: reserve connection: %w", err)
	}
	defer conn.Close()

	if err := acquireMigrationLock(ctx, conn, advisoryLockKey); err != nil {
		return err
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, advisoryLockKey)
	}()

	if _, err := conn.ExecContext(ctx, fmt.Sprintf(`SET lock_timeout = %d`, migrationLockTimeout.Milliseconds())); err != nil {
		return fmt.Errorf("migration: set lock timeout: %w", err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), `RESET lock_timeout`)
	}()

	if _, err := conn.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version BIGINT PRIMARY KEY,
			name TEXT NOT NULL,
			checksum CHAR(64) NOT NULL,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`); err != nil {
		return fmt.Errorf("migration: create history table: %w", err)
	}

	applied, err := appliedMigrations(ctx, conn)
	if err != nil {
		return err
	}

	for _, item := range migrations {
		if chk, ok := applied[item.Version]; ok {
			if chk != item.Checksum {
				return fmt.Errorf("migration: checksum mismatch for version %06d", item.Version)
			}
			continue
		}
		if err := applyWithRetry(ctx, conn, item); err != nil {
			return err
		}
	}

	return nil
}

// RunMigrationsFSPool applies versioned, checksummed SQL migrations embedded in an fs.FS using a pgxpool.Pool.
func RunMigrationsFSPool(ctx context.Context, pool *pgxpool.Pool, files fs.FS, sqlDir string, advisoryLockKey int64) error {
	if pool == nil {
		return errors.New("migration: nil pool")
	}
	db := stdlib.OpenDBFromPool(pool)
	defer db.Close()
	return RunMigrationsFS(ctx, db, files, sqlDir, advisoryLockKey)
}

func appliedMigrations(ctx context.Context, conn *sql.Conn) (map[int64]string, error) {
	rows, err := conn.QueryContext(ctx, `SELECT version, checksum FROM schema_migrations ORDER BY version`)
	if err != nil {
		return nil, fmt.Errorf("migration: read history: %w", err)
	}
	defer rows.Close()

	applied := make(map[int64]string)
	for rows.Next() {
		var version int64
		var chk string
		if err := rows.Scan(&version, &chk); err != nil {
			return nil, fmt.Errorf("migration: scan history: %w", err)
		}
		applied[version] = chk
	}
	return applied, rows.Err()
}

// acquireMigrationLock polls: a session blocked in pg_advisory_lock keeps a snapshot that CREATE INDEX CONCURRENTLY waits for.
func acquireMigrationLock(ctx context.Context, conn *sql.Conn, key int64) error {
	for {
		var ok bool
		if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&ok); err != nil {
			return fmt.Errorf("migration: acquire advisory lock: %w", err)
		}
		if ok {
			return nil
		}
		if err := sleepContext(ctx, 500*time.Millisecond); err != nil {
			return fmt.Errorf("migration: acquire advisory lock: %w", err)
		}
	}
}

// applyWithRetry runs one file again when it lost a lock to live traffic; nothing of a failed transaction remains.
func applyWithRetry(ctx context.Context, conn *sql.Conn, item MigrationItem) error {
	for attempt := 1; ; attempt++ {
		started := time.Now()
		err := applyMigration(ctx, conn, item)
		if err == nil {
			log.Printf("migration %06d %s: applied in %s (attempt %d)", item.Version, item.Name, time.Since(started).Round(time.Millisecond), attempt)
			return nil
		}
		if attempt == migrationMaxAttempts || (!IsDeadlock(err) && PgErrorCode(err) != CodeLockNotAvailable) {
			return err
		}
		log.Printf("migration %06d %s: attempt %d lost a lock, retrying: %v", item.Version, item.Name, attempt, err)
		if err := sleepContext(ctx, min(time.Duration(attempt)*250*time.Millisecond, migrationMaxBackoff)); err != nil {
			return fmt.Errorf("migration %06d: %w", item.Version, err)
		}
	}
}

func sleepContext(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// noTransactionStatements returns the statements of a no-transaction file; ok is false for an ordinary file.
func noTransactionStatements(body string) (statements []string, ok bool) {
	rest, ok := strings.CutPrefix(body, noTransactionDirective+"\n")
	if !ok {
		return nil, false
	}
	return strings.Split(rest, nextStatementDirective), true
}

func recordMigration(ctx context.Context, db interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}, item MigrationItem,
) error {
	if _, err := db.ExecContext(ctx,
		`INSERT INTO schema_migrations (version, name, checksum) VALUES ($1, $2, $3)`,
		item.Version, item.Name, item.Checksum,
	); err != nil {
		return fmt.Errorf("migration %06d: record: %w", item.Version, err)
	}
	return nil
}

func applyMigration(ctx context.Context, conn *sql.Conn, item MigrationItem) error {
	if statements, ok := noTransactionStatements(item.SQL); ok {
		for _, statement := range statements {
			if _, err := conn.ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("migration %06d: execute: %w", item.Version, err)
			}
		}
		return recordMigration(ctx, conn, item)
	}

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("migration %06d: begin: %w", item.Version, err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, item.SQL); err != nil {
		return fmt.Errorf("migration %06d: execute: %w", item.Version, err)
	}
	if err := recordMigration(ctx, tx, item); err != nil {
		return err
	}
	return tx.Commit()
}

// LoadMigrations parses and orders embedded SQL migration files
func LoadMigrations(files fs.FS, sqlDir string) ([]MigrationItem, error) {
	entries, err := fs.ReadDir(files, sqlDir)
	if err != nil {
		return nil, fmt.Errorf("migration: read embedded files: %w", err)
	}

	result := make([]MigrationItem, 0, len(entries))
	versions := make(map[int64]struct{}, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		version, name, ok := ParseMigrationName(entry.Name())
		if !ok {
			// Down migrations are not applied by this runner. Any other .sql
			// file is almost certainly a misnamed up migration, so fail loudly
			// instead of silently skipping it.
			if strings.HasSuffix(entry.Name(), ".sql") && !strings.HasSuffix(entry.Name(), ".down.sql") {
				return nil, fmt.Errorf("migration: %s does not match NNNNNN_name.up.sql", entry.Name())
			}
			continue
		}
		if _, exists := versions[version]; exists {
			return nil, fmt.Errorf("migration: duplicate version %06d", version)
		}
		body, err := fs.ReadFile(files, path.Join(sqlDir, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("migration: read %s: %w", entry.Name(), err)
		}
		versions[version] = struct{}{}
		result = append(result, MigrationItem{
			Version:  version,
			Name:     name,
			SQL:      string(body),
			Checksum: ComputeChecksum(body),
		})
	}

	sort.Slice(result, func(i, j int) bool {
		return result[i].Version < result[j].Version
	})
	return result, nil
}

// ParseMigrationName parses filename pattern (e.g. 000001_name.up.sql)
func ParseMigrationName(filename string) (int64, string, bool) {
	match := migrationNamePattern.FindStringSubmatch(filename)
	if match == nil {
		return 0, "", false
	}
	version, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil || version == 0 {
		return 0, "", false
	}
	return version, match[2], true
}

// ComputeChecksum computes sha256 checksum hex
func ComputeChecksum(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}
