package migration

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strconv"
)

const advisoryLockKey int64 = 0x617574685F737663 // "auth_svc"

var migrationNamePattern = regexp.MustCompile(`^([0-9]{6})_([a-z0-9][a-z0-9_]*)\.up\.sql$`)

//go:embed sql/*.up.sql
var migrationFiles embed.FS

type migration struct {
	Version  int64
	Name     string
	SQL      string
	Checksum string
}

// Run applies all pending embedded migrations in version order.
func Run(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return errors.New("migration: nil database")
	}

	migrations, err := loadMigrations(migrationFiles)
	if err != nil {
		return err
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("migration: reserve connection: %w", err)
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, advisoryLockKey); err != nil {
		return fmt.Errorf("migration: acquire advisory lock: %w", err)
	}
	defer func() {
		// Unlock with a non-cancelled context; closing the dedicated connection is
		// the final safety net if PostgreSQL is no longer reachable.
		_, _ = conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, advisoryLockKey)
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
		if checksum, ok := applied[item.Version]; ok {
			if checksum != item.Checksum {
				return fmt.Errorf("migration: checksum mismatch for version %06d", item.Version)
			}
			continue
		}
		if err := applyMigration(ctx, conn, item); err != nil {
			return err
		}
	}

	return nil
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
		var checksum string
		if err := rows.Scan(&version, &checksum); err != nil {
			return nil, fmt.Errorf("migration: scan history: %w", err)
		}
		applied[version] = checksum
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("migration: iterate history: %w", err)
	}
	return applied, nil
}

func applyMigration(ctx context.Context, conn *sql.Conn, item migration) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("migration %06d: begin: %w", item.Version, err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, item.SQL); err != nil {
		return fmt.Errorf("migration %06d: execute: %w", item.Version, err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO schema_migrations (version, name, checksum) VALUES ($1, $2, $3)`,
		item.Version, item.Name, item.Checksum,
	); err != nil {
		return fmt.Errorf("migration %06d: record: %w", item.Version, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migration %06d: commit: %w", item.Version, err)
	}
	return nil
}

func loadMigrations(files fs.FS) ([]migration, error) {
	entries, err := fs.ReadDir(files, "sql")
	if err != nil {
		return nil, fmt.Errorf("migration: read embedded files: %w", err)
	}

	result := make([]migration, 0, len(entries))
	versions := make(map[int64]struct{}, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		version, name, ok := parseMigrationName(entry.Name())
		if !ok {
			continue
		}
		if _, exists := versions[version]; exists {
			return nil, fmt.Errorf("migration: duplicate version %06d", version)
		}
		body, err := fs.ReadFile(files, path.Join("sql", entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("migration: read %s: %w", entry.Name(), err)
		}
		versions[version] = struct{}{}
		result = append(result, migration{
			Version:  version,
			Name:     name,
			SQL:      string(body),
			Checksum: checksum(body),
		})
	}

	sort.Slice(result, func(i, j int) bool {
		return result[i].Version < result[j].Version
	})
	return result, nil
}

func parseMigrationName(filename string) (int64, string, bool) {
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

func checksum(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}
