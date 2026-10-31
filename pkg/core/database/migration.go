package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
)

var migrationNamePattern = regexp.MustCompile(`^([0-9]{6})_([a-z0-9][a-z0-9_]*)\.up\.sql$`)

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

	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, advisoryLockKey); err != nil {
		return fmt.Errorf("migration: acquire advisory lock: %w", err)
	}
	defer func() {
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
		if chk, ok := applied[item.Version]; ok {
			if chk != item.Checksum {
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

func applyMigration(ctx context.Context, conn *sql.Conn, item MigrationItem) error {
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
