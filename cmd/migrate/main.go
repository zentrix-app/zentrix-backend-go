package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/migrations"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"gopkg.in/yaml.v3"
)

const (
	advisoryLockKey int64         = 0x617574685F737663 // matches existing advisory lock
	defaultTimeout  time.Duration = 30 * time.Minute   // retries and backfills on a live database
)

type fileConfig struct {
	Database database.DatabaseConfig `yaml:"database"`
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:]); err != nil {
		log.Fatalf("migrate: %v", err)
	}
}

func run(ctx context.Context, args []string) error {
	fsFlags := flag.NewFlagSet("migrate", flag.ContinueOnError)
	configPath := fsFlags.String("config", "", "path to config YAML file (optional)")
	dsnFlag := fsFlags.String("dsn", "", "PostgreSQL DSN string (optional)")
	dirFlag := fsFlags.String("dir", "", "path to migrations directory on disk (defaults to embedded migrations)")

	if err := fsFlags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	dbConfig, err := resolveDatabaseConfig(*configPath, *dsnFlag)
	if err != nil {
		return fmt.Errorf("resolve config: %w", err)
	}

	log.Printf("==> Connecting to database %s:%s/%s (user: %s)...", dbConfig.Host, dbConfig.Port, dbConfig.DBName, dbConfig.User)

	ctxTimeout, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	pool, err := database.InitDatabase(ctxTimeout, dbConfig)
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}
	defer pool.Close()

	var migrationFiles fs.FS = migrations.FS
	var sqlDir = "."
	if *dirFlag != "" {
		log.Printf("==> Loading migrations from disk directory: %s", *dirFlag)
		migrationFiles = os.DirFS(*dirFlag)
	} else {
		log.Println("==> Loading embedded migrations...")
	}

	items, err := database.LoadMigrations(migrationFiles, sqlDir)
	if err != nil {
		return fmt.Errorf("load migrations: %w", err)
	}
	log.Printf("==> Discovered %d migration(s):", len(items))
	for _, it := range items {
		log.Printf("    [%06d] %s", it.Version, it.Name)
	}

	log.Println("==> Applying migrations...")
	if err := database.RunMigrationsFSPool(ctxTimeout, pool, migrationFiles, sqlDir, advisoryLockKey); err != nil {
		return fmt.Errorf("run migrations: %w", err)
	}

	log.Println("==> [SUCCESS] All database migrations applied successfully!")
	return nil
}

func resolveDatabaseConfig(configPath, dsn string) (database.DatabaseConfig, error) {
	cfg := database.DatabaseConfig{
		Host:            "localhost",
		Port:            "5432",
		SSLMode:         "disable",
		MaxOpenConns:    10,
		MaxIdleConns:    2,
		ConnMaxLifetime: 10 * time.Minute,
	}

	if configPath != "" {
		if err := applyConfigFile(configPath, &cfg); err != nil {
			return cfg, err
		}
	}

	applyEnvOverrides(&cfg)

	if dsn != "" {
		if err := applyDSN(dsn, &cfg); err != nil {
			return cfg, err
		}
	}

	if err := validateConfig(cfg); err != nil {
		return cfg, err
	}

	return cfg, nil
}

func applyConfigFile(path string, cfg *database.DatabaseConfig) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read config file: %w", err)
	}
	var fc fileConfig
	if err := yaml.Unmarshal(data, &fc); err != nil {
		return fmt.Errorf("parse config YAML: %w", err)
	}
	if fc.Database.Host != "" {
		cfg.Host = fc.Database.Host
	}
	if fc.Database.Port != "" {
		cfg.Port = fc.Database.Port
	}
	if fc.Database.User != "" {
		cfg.User = fc.Database.User
	}
	if fc.Database.Password != "" {
		cfg.Password = fc.Database.Password
	}
	if fc.Database.DBName != "" {
		cfg.DBName = fc.Database.DBName
	}
	if fc.Database.SSLMode != "" {
		cfg.SSLMode = fc.Database.SSLMode
	}
	return nil
}

func applyEnvOverrides(cfg *database.DatabaseConfig) {
	cfg.Host = getEnv("DB_HOST", cfg.Host)
	cfg.Port = getEnv("DB_PORT", cfg.Port)
	cfg.User = getEnv("DB_USER", cfg.User)
	cfg.Password = getEnv("DB_PASSWORD", cfg.Password)
	cfg.DBName = getEnv("DB_NAME", cfg.DBName)
	cfg.SSLMode = getEnv("DB_SSLMODE", cfg.SSLMode)
}

func applyDSN(dsn string, cfg *database.DatabaseConfig) error {
	parsed, err := url.Parse(dsn)
	if err != nil {
		return fmt.Errorf("invalid dsn: %w", err)
	}
	if parsed.Hostname() != "" {
		cfg.Host = parsed.Hostname()
	}
	if parsed.Port() != "" {
		cfg.Port = parsed.Port()
	}
	if parsed.User != nil {
		cfg.User = parsed.User.Username()
		if p, ok := parsed.User.Password(); ok {
			cfg.Password = p
		}
	}
	if db := strings.TrimPrefix(parsed.Path, "/"); db != "" {
		cfg.DBName = db
	}
	if ssl := parsed.Query().Get("sslmode"); ssl != "" {
		cfg.SSLMode = ssl
	}
	return nil
}

func validateConfig(cfg database.DatabaseConfig) error {
	if cfg.User == "" {
		return errors.New("missing database user: set DB_USER or provide --config / --dsn")
	}
	if cfg.Password == "" {
		return errors.New("missing database password: set DB_PASSWORD or provide --config / --dsn")
	}
	if cfg.DBName == "" {
		return errors.New("missing database name: set DB_NAME or provide --config / --dsn")
	}
	return nil
}

func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}
