package main

import (
	"os"
	"path/filepath"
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
	if items[0].Version != 1 {
		t.Errorf("expected migration version 1 first, got %d", items[0].Version)
	}
	if items[1].Version != 2 {
		t.Errorf("expected migration version 2 second, got %d", items[1].Version)
	}
}

func TestResolveDatabaseConfig_WithEnv(t *testing.T) {
	t.Setenv("DB_USER", "env_user")
	t.Setenv("DB_PASSWORD", "env_secret")
	t.Setenv("DB_NAME", "zentrix_db")

	cfg := resolveDatabaseConfig("", "")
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
	cfg := resolveDatabaseConfig("", dsn)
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

	cfg := resolveDatabaseConfig(cfgFile, "")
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

	cfg := resolveDatabaseConfig(cfgFile, "")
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
	// non-overridden fields still come from yaml
	if cfg.User != "yaml-user" {
		t.Errorf("got user %s, want yaml-user", cfg.User)
	}
}
