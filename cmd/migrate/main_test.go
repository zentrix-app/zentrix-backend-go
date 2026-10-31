package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zentrix-app/zentrix-backend-go/migrations"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
)

func TestEmbeddedMigrationsValid(t *testing.T) {
	items, err := database.LoadMigrations(migrations.FS, ".")
	if err != nil {
		t.Fatalf("failed to load embedded migrations: %v", err)
	}
	if len(items) < 2 {
		t.Fatalf("expected at least 2 migrations, got %d", len(items))
	}
	for i, item := range items {
		if item.Version <= 0 {
			t.Errorf("migration [%d] invalid version: %d", i, item.Version)
		}
		if item.Name == "" {
			t.Errorf("migration [%d] empty name", i)
		}
		if len(item.Checksum) != 64 {
			t.Errorf("migration [%d] invalid sha256 checksum length: %d", i, len(item.Checksum))
		}
		if i > 0 && item.Version <= items[i-1].Version {
			t.Errorf("migrations not strictly ascending: %d <= %d", item.Version, items[i-1].Version)
		}
	}
}

func TestResolveDatabaseConfig_WithEnv(t *testing.T) {
	t.Setenv("DB_USER", "env_user")
	t.Setenv("DB_PASSWORD", "env_secret")
	t.Setenv("DB_NAME", "zentrix_db")

	cfg, err := resolveDatabaseConfig("", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Host != "localhost" {
		t.Errorf("got host %s, want localhost", cfg.Host)
	}
	if cfg.Port != "5432" {
		t.Errorf("got port %s, want 5432", cfg.Port)
	}
	if cfg.User != "env_user" {
		t.Errorf("got user %s, want env_user", cfg.User)
	}
	if cfg.Password != "env_secret" {
		t.Errorf("got password %s, want env_secret", cfg.Password)
	}
	if cfg.DBName != "zentrix_db" {
		t.Errorf("got dbname %s, want zentrix_db", cfg.DBName)
	}
	if cfg.SSLMode != "disable" {
		t.Errorf("got sslmode %s, want disable", cfg.SSLMode)
	}
}

func TestResolveDatabaseConfig_DSN(t *testing.T) {
	dsn := "postgres://myuser:mypass@db.host.internal:5432/customdb?sslmode=require"
	cfg, err := resolveDatabaseConfig("", dsn)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Host != "db.host.internal" {
		t.Errorf("got host %s, want db.host.internal", cfg.Host)
	}
	if cfg.Port != "5432" {
		t.Errorf("got port %s, want 5432", cfg.Port)
	}
	if cfg.User != "myuser" {
		t.Errorf("got user %s, want myuser", cfg.User)
	}
	if cfg.Password != "mypass" {
		t.Errorf("got password %s, want mypass", cfg.Password)
	}
	if cfg.DBName != "customdb" {
		t.Errorf("got dbname %s, want customdb", cfg.DBName)
	}
	if cfg.SSLMode != "require" {
		t.Errorf("got sslmode %s, want require", cfg.SSLMode)
	}
}

func TestResolveDatabaseConfig_ConfigFile(t *testing.T) {
	tempDir := t.TempDir()
	cfgFile := filepath.Join(tempDir, "config.yaml")
	yamlContent := `
database:
  host: "custom-host"
  port: "5434"
  user: "pguser"
  password: "pgpassword"
  dbname: "prod-db"
  sslmode: "verify-full"
`
	if err := os.WriteFile(cfgFile, []byte(yamlContent), 0o600); err != nil {
		t.Fatalf("failed to write temp config: %v", err)
	}

	cfg, err := resolveDatabaseConfig(cfgFile, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Host != "custom-host" {
		t.Errorf("got host %s, want custom-host", cfg.Host)
	}
	if cfg.Port != "5434" {
		t.Errorf("got port %s, want 5434", cfg.Port)
	}
	if cfg.User != "pguser" {
		t.Errorf("got user %s, want pguser", cfg.User)
	}
	if cfg.Password != "pgpassword" {
		t.Errorf("got password %s, want pgpassword", cfg.Password)
	}
	if cfg.DBName != "prod-db" {
		t.Errorf("got dbname %s, want prod-db", cfg.DBName)
	}
	if cfg.SSLMode != "verify-full" {
		t.Errorf("got sslmode %s, want verify-full", cfg.SSLMode)
	}
}

func TestResolveDatabaseConfig_EnvOverridesConfigFile(t *testing.T) {
	tempDir := t.TempDir()
	cfgFile := filepath.Join(tempDir, "config.yaml")
	yamlContent := `
database:
  host: "from-yaml-host"
  port: "5434"
  user: "yaml-user"
  password: "yaml-password"
  dbname: "yaml-db"
  sslmode: "disable"
`
	if err := os.WriteFile(cfgFile, []byte(yamlContent), 0o600); err != nil {
		t.Fatalf("failed to write temp config: %v", err)
	}

	t.Setenv("DB_HOST", "env-host-override")
	t.Setenv("DB_PORT", "9999")
	t.Setenv("DB_PASSWORD", "env-password-override")
	t.Setenv("DB_NAME", "env-dbname-override")

	cfg, err := resolveDatabaseConfig(cfgFile, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Host != "env-host-override" {
		t.Errorf("got host %s, want env-host-override", cfg.Host)
	}
	if cfg.Port != "9999" {
		t.Errorf("got port %s, want 9999", cfg.Port)
	}
	if cfg.Password != "env-password-override" {
		t.Errorf("got password %s, want env-password-override", cfg.Password)
	}
	if cfg.DBName != "env-dbname-override" {
		t.Errorf("got dbname %s, want env-dbname-override", cfg.DBName)
	}
	if cfg.User != "yaml-user" {
		t.Errorf("got user %s, want yaml-user", cfg.User)
	}
}

func TestResolveDatabaseConfig_MissingCredentials(t *testing.T) {
	tests := []struct {
		name        string
		envUser     string
		envPass     string
		envDB       string
		errContains string
	}{
		{
			name:        "missing user",
			envUser:     "",
			envPass:     "secret",
			envDB:       "mydb",
			errContains: "missing database user",
		},
		{
			name:        "missing password",
			envUser:     "myuser",
			envPass:     "",
			envDB:       "mydb",
			errContains: "missing database password",
		},
		{
			name:        "missing dbname",
			envUser:     "myuser",
			envPass:     "secret",
			envDB:       "",
			errContains: "missing database name",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DB_USER", tc.envUser)
			t.Setenv("DB_PASSWORD", tc.envPass)
			t.Setenv("DB_NAME", tc.envDB)

			_, err := resolveDatabaseConfig("", "")
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.errContains)
			}
			if !strings.Contains(err.Error(), tc.errContains) {
				t.Errorf("error %q does not contain %q", err.Error(), tc.errContains)
			}
		})
	}
}

func TestResolveDatabaseConfig_InvalidFile(t *testing.T) {
	t.Run("file not found", func(t *testing.T) {
		_, err := resolveDatabaseConfig("non_existent_file.yaml", "")
		if err == nil {
			t.Fatal("expected error for non-existent file, got nil")
		}
	})

	t.Run("invalid yaml syntax", func(t *testing.T) {
		tempDir := t.TempDir()
		cfgFile := filepath.Join(tempDir, "bad.yaml")
		if err := os.WriteFile(cfgFile, []byte("invalid:\n  - : bad yaml"), 0o600); err != nil {
			t.Fatalf("failed to write temp file: %v", err)
		}
		_, err := resolveDatabaseConfig(cfgFile, "")
		if err == nil {
			t.Fatal("expected error for bad yaml, got nil")
		}
	})
}

func TestResolveDatabaseConfig_InvalidDSN(t *testing.T) {
	_, err := resolveDatabaseConfig("", "postgres://user:pass@invalid%xx/db")
	if err == nil {
		t.Fatal("expected error for invalid dsn, got nil")
	}
}

func TestRun_InvalidFlags(t *testing.T) {
	err := run(context.Background(), []string{"-unknown-flag"})
	if err == nil {
		t.Fatal("expected error for unknown flag, got nil")
	}
}

func TestRun_HelpFlag(t *testing.T) {
	err := run(context.Background(), []string{"-help"})
	if err != nil {
		t.Fatalf("expected nil for -help flag, got: %v", err)
	}
}
