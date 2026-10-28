package main

import (
	"context"
	"flag"
	"io/fs"
	"log"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/migrations"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"gopkg.in/yaml.v3"
)

const advisoryLockKey int64 = 0x617574685F737663 // matches existing "auth_svc" advisory lock

type fileConfig struct {
	Database database.DatabaseConfig `yaml:"database"`
}

func main() {
	configPath := flag.String("config", "", "path to config YAML file (optional)")
	dsnFlag := flag.String("dsn", "", "PostgreSQL DSN string (optional)")
	dirFlag := flag.String("dir", "", "path to migrations directory on disk (defaults to embedded migrations)")
	flag.Parse()

	dbConfig := resolveDatabaseConfig(*configPath, *dsnFlag)

	log.Printf("==> Connecting to database %s:%s/%s (user: %s)...", dbConfig.Host, dbConfig.Port, dbConfig.DBName, dbConfig.User)

	db, err := database.InitDatabase(dbConfig)
	if err != nil {
		log.Fatalf("failed to connect to database: %v", err)
	}
	defer func() {
		_ = database.CloseDatabase(db)
	}()

	sqlDB, err := db.DB()
	if err != nil {
		log.Fatalf("failed to get sql.DB: %v", err)
	}

	var migrationFiles fs.FS
	var sqlDir = "."

	if *dirFlag != "" {
		log.Printf("==> Loading migrations from disk directory: %s", *dirFlag)
		migrationFiles = os.DirFS(*dirFlag)
	} else {
		log.Println("==> Loading embedded migrations...")
		migrationFiles = migrations.FS
	}

	items, err := database.LoadMigrations(migrationFiles, sqlDir)
	if err != nil {
		log.Fatalf("failed to load migrations: %v", err)
	}
	log.Printf("==> Discovered %d migration(s):", len(items))
	for _, it := range items {
		log.Printf("    [%06d] %s", it.Version, it.Name)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	log.Println("==> Applying migrations...")
	if err := database.RunMigrationsFS(ctx, sqlDB, migrationFiles, sqlDir, advisoryLockKey); err != nil {
		log.Fatalf("migration failed: %v", err)
	}

	log.Println("==> [SUCCESS] All database migrations applied successfully!")
}

// resolveDatabaseConfig follows the 12-factor pattern:
// Defaults < Config File (YAML) < Environment Variables < DSN flag
// It enforces fail-fast validation when required credentials are missing.
func resolveDatabaseConfig(configPath, dsn string) database.DatabaseConfig {
	cfg := database.DatabaseConfig{
		Host:            "localhost",
		Port:            "5432",
		SSLMode:         "disable",
		MaxOpenConns:    10,
		MaxIdleConns:    2,
		ConnMaxLifetime: 10 * time.Minute,
	}

	// 1. Override from YAML config file (if provided)
	if configPath != "" {
		data, err := os.ReadFile(configPath)
		if err != nil {
			log.Fatalf("failed to read config file %s: %v", configPath, err)
		}
		var fc fileConfig
		if err := yaml.Unmarshal(data, &fc); err != nil {
			log.Fatalf("failed to parse config YAML: %v", err)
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
	}

	// 2. Override from environment variables (takes precedence over config file)
	cfg.Host = getEnv("DB_HOST", cfg.Host)
	cfg.Port = getEnv("DB_PORT", cfg.Port)
	cfg.User = getEnv("DB_USER", cfg.User)
	cfg.Password = getEnv("DB_PASSWORD", cfg.Password)
	cfg.DBName = getEnv("DB_NAME", cfg.DBName)
	cfg.SSLMode = getEnv("DB_SSLMODE", cfg.SSLMode)

	// 3. Override from explicit DSN flag (highest precedence)
	if dsn != "" {
		parsed, err := url.Parse(dsn)
		if err != nil {
			log.Fatalf("invalid dsn: %v", err)
		}
		cfg.Host = parsed.Hostname()
		if parsed.Port() != "" {
			cfg.Port = parsed.Port()
		}
		if parsed.User != nil {
			cfg.User = parsed.User.Username()
			if p, ok := parsed.User.Password(); ok {
				cfg.Password = p
			}
		}
		cfg.DBName = strings.TrimPrefix(parsed.Path, "/")
		if ssl := parsed.Query().Get("sslmode"); ssl != "" {
			cfg.SSLMode = ssl
		}
	}

	// 4. Fail-Fast validation: Ensure required credentials exist
	if cfg.User == "" {
		log.Fatal("missing database user: set DB_USER or provide --config / --dsn")
	}
	if cfg.Password == "" {
		log.Fatal("missing database password: set DB_PASSWORD or provide --config / --dsn")
	}
	if cfg.DBName == "" {
		log.Fatal("missing database name: set DB_NAME or provide --config / --dsn")
	}

	return cfg
}

func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}
