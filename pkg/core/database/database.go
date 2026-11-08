package database

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

// DatabaseConfig holds database connection configuration.
type DatabaseConfig struct {
	Host               string        `yaml:"host" json:"host"`
	Port               string        `yaml:"port" json:"port"`
	User               string        `yaml:"user" json:"user"`
	Password           string        `yaml:"password" json:"password"`
	DBName             string        `yaml:"dbname" json:"dbname"`
	SSLMode            string        `yaml:"sslmode" json:"sslmode"`
	MaxOpenConns       int           `yaml:"maxOpenConns" json:"maxOpenConns"`
	MaxIdleConns       int           `yaml:"maxIdleConns" json:"maxIdleConns"`
	ConnMaxLifetime    time.Duration `yaml:"connMaxLifetime" json:"connMaxLifetime"`
	ConnMaxIdleTime    time.Duration `yaml:"connMaxIdleTime" json:"connMaxIdleTime"`
	SlowQueryThreshold time.Duration `yaml:"slowQueryThreshold" json:"slowQueryThreshold"`
	Logger             logger.Logger `yaml:"-" json:"-"`
}

// pingTimeout bounds the startup connectivity check.
const pingTimeout = 5 * time.Second

// DSN builds a postgres:// URL. Credentials and database name are escaped, so
// passwords containing spaces, quotes or '@' are passed through intact.
func (c DatabaseConfig) DSN() string {
	u := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(c.User, c.Password),
		Host:   net.JoinHostPort(c.Host, c.Port),
		Path:   "/" + c.DBName,
	}
	if c.SSLMode != "" {
		u.RawQuery = url.Values{"sslmode": {c.SSLMode}}.Encode()
	}
	return u.String()
}

// InitDatabase initializes a PostgreSQL connection pool using pgxpool.
func InitDatabase(ctx context.Context, config DatabaseConfig) (*pgxpool.Pool, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	poolConfig, err := pgxpool.ParseConfig(config.DSN())
	if err != nil {
		return nil, fmt.Errorf("parse pool config: %w", err)
	}

	if config.MaxOpenConns > 0 {
		poolConfig.MaxConns = int32(config.MaxOpenConns)
	}
	if config.MaxIdleConns > 0 {
		poolConfig.MinConns = int32(config.MaxIdleConns)
	}
	if config.ConnMaxLifetime > 0 {
		poolConfig.MaxConnLifetime = config.ConnMaxLifetime
	}
	if config.ConnMaxIdleTime > 0 {
		poolConfig.MaxConnIdleTime = config.ConnMaxIdleTime
	}

	if config.Logger != nil {
		poolConfig.ConnConfig.Tracer = NewSlowQueryTracer(config.Logger, config.SlowQueryThreshold)
	}

	pingCtx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()

	pool, err := pgxpool.NewWithConfig(pingCtx, poolConfig)
	if err != nil {
		return nil, fmt.Errorf("connect database pool: %w", err)
	}

	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database pool: %w", err)
	}

	return pool, nil
}

// CloseDatabase closes the connection pool.
func CloseDatabase(pool *pgxpool.Pool) error {
	if pool != nil {
		pool.Close()
	}
	return nil
}

// Ping verifies database connectivity on an existing pool.
func Ping(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return errors.New("database: nil pool")
	}
	return pool.Ping(ctx)
}

// PoolStatsSnapshot captures a point-in-time snapshot of connection pool usage.
type PoolStatsSnapshot struct {
	TotalConns        int32
	IdleConns         int32
	AcquiredConns     int32
	ConstructingConns int32
	MaxConns          int32
}

// PoolStats returns current pool metrics or an empty snapshot if pool is nil.
func PoolStats(pool *pgxpool.Pool) PoolStatsSnapshot {
	if pool == nil {
		return PoolStatsSnapshot{}
	}
	s := pool.Stat()
	return PoolStatsSnapshot{
		TotalConns:        s.TotalConns(),
		IdleConns:         s.IdleConns(),
		AcquiredConns:     s.AcquiredConns(),
		ConstructingConns: s.ConstructingConns(),
		MaxConns:          s.MaxConns(),
	}
}
