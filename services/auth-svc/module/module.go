// Package module wires auth-svc so it runs as its own binary or inside a combined one.
package module

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/redis/go-redis/v9"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/app"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/useraccess"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/config"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/http"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/sso"
)

// Module is the auth bounded context: users, admins, tenants and token issuing.
type Module struct {
	cfg        *config.Config
	log        logger.Logger
	metrics    *telemetry.Metrics
	db         *pgxpool.Pool
	dbOwned    bool
	jwtManager *security.JWTManager
	handlers   http.Handlers
}

var _ app.Module = (*Module)(nil)

// Option configures the auth module.
type Option func(*options)

type options struct {
	db         *pgxpool.Pool
	tokenStore service.TokenStore
	metrics    *telemetry.Metrics
	logger     logger.Logger
}

// WithDatabase allows sharing an existing database pool.
func WithDatabase(db *pgxpool.Pool) Option {
	return func(o *options) {
		o.db = db
	}
}

// WithTokenStore allows injecting a custom TokenStore (e.g. for testing or external Redis).
func WithTokenStore(ts service.TokenStore) Option {
	return func(o *options) {
		o.tokenStore = ts
	}
}

// WithMetrics allows sharing an existing Prometheus telemetry registry (e.g. in monoservice mode).
func WithMetrics(m *telemetry.Metrics) Option {
	return func(o *options) {
		o.metrics = m
	}
}

// WithLogger allows sharing an existing logger (e.g. in monoservice mode).
func WithLogger(log logger.Logger) Option {
	return func(o *options) {
		o.logger = log
	}
}

// New loads the auth config from the environment and wires every dependency.
func New(opts ...Option) (*Module, error) {
	var opt options
	for _, fn := range opts {
		fn(&opt)
	}
	return newModule(config.LoadConfig(), opt)
}

func newModule(cfg *config.Config, opt options) (*Module, error) {
	appLogger := opt.logger
	if appLogger == nil {
		logFormat := "console"
		if !cfg.IsLocal() {
			logFormat = "json"
		}
		appLogger = logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{
			Path:                 cfg.Logger.Path,
			File:                 cfg.Logger.File,
			Prefix:               cfg.Logger.Prefix,
			Level:                cfg.Logger.Level,
			TimeFormat:           cfg.Logger.TimeFormat,
			Header:               cfg.Logger.Header,
			StSkip:               cfg.Logger.StSkip,
			Stdout:               cfg.Logger.Stdout,
			RotateSize:           cfg.Logger.RotateSize,
			RotateExpire:         cfg.Logger.RotateExpire,
			RotateBackupLimit:    cfg.Logger.RotateBackupLimit,
			RotateBackupCompress: cfg.Logger.RotateBackupCompress,
			Format:               logFormat,
		}))
	}

	metrics := opt.metrics
	if metrics == nil {
		metrics = telemetry.NewMetrics("auth_svc")
	}

	jwtManager, err := security.NewJWTManager(security.JWTConfig{
		PrivateKeyPEM: cfg.Auth.JwtPrivateKeyPEM,
		KeyID:         cfg.Auth.JwtKeyId,
		AccessExpiry:  time.Duration(cfg.Auth.AccessTokenExpireMinute) * time.Minute,
		RefreshExpiry: time.Duration(cfg.Auth.RefreshTokenExpireMinute) * time.Minute,
	})
	if err != nil {
		return nil, fmt.Errorf("jwt manager: %w", err)
	}

	var db *pgxpool.Pool
	var dbOwned bool
	if opt.db != nil {
		db = opt.db
	} else {
		dbConfig := database.DatabaseConfig{
			Host:            cfg.Database.Host,
			Port:            cfg.Database.Port,
			User:            cfg.Database.User,
			Password:        cfg.Database.Password,
			DBName:          cfg.Database.DBName,
			SSLMode:         cfg.Database.SSLMode,
			MaxOpenConns:    cfg.Database.MaxOpenConns,
			MaxIdleConns:    cfg.Database.MaxIdleConns,
			ConnMaxLifetime: time.Duration(cfg.Database.ConnMaxLifetime) * time.Hour,
		}
		var err error
		db, err = database.InitDatabase(context.Background(), dbConfig)
		if err != nil {
			return nil, fmt.Errorf("init database: %w", err)
		}
		dbOwned = true
	}

	secretCipher, ticketCipher, err := newSSOCiphers(cfg, appLogger)
	if err != nil {
		if dbOwned {
			_ = database.CloseDatabase(db)
		}
		return nil, err
	}
	ssoClient, err := sso.NewClient(ticketCipher, sso.Config{
		AllowedRedirectURIs: cfg.Auth.SSO.AllowedRedirectURIs,
		TenantRedirectURI:   cfg.Auth.SSO.TenantRedirectURI,
		DefaultTenant:       cfg.Auth.SSO.DefaultTenant,
		TicketTTL:           time.Duration(cfg.Auth.SSO.TicketTTLMinute) * time.Minute,
		HTTPTimeout:         time.Duration(cfg.Auth.SSO.HTTPTimeoutSecond) * time.Second,
		AllowPrivateHosts:   cfg.IsLocal(),
	})
	if err != nil {
		if dbOwned {
			_ = database.CloseDatabase(db)
		}
		return nil, fmt.Errorf("SSO callbacks (AUTH_SSO_REDIRECT_URIS, AUTH_SSO_TENANT_REDIRECT_URI): %w", err)
	}

	tokenStore := opt.tokenStore
	if tokenStore == nil {
		if tokenStore, err = initTokenStore(cfg, appLogger); err != nil {
			if dbOwned {
				_ = database.CloseDatabase(db)
			}
			return nil, err
		}
	}

	userRepo := repository.NewUserRepository(db)
	adminRepo := repository.NewAdminRepository(db)
	tenantRepo := repository.NewTenantRepository(db)
	tenantUserRepo := repository.NewTenantUserRepository(db)
	authService := service.NewAuthService(userRepo, adminRepo, tenantRepo, tenantUserRepo, ssoClient, secretCipher, jwtManager, appLogger,
		service.WithTokenStore(tokenStore),
		service.WithAllowMissingAdminTOTP(cfg.IsLocal()),
		service.WithMetrics(metrics),
		service.WithAdminEmailLogin(cfg.Auth.AdminLoginEmails, repository.QueueEmail(db)),
	)
	adminOps, err := service.NewAdminOps(authService, db, cfg.IsLocal())
	if err != nil {
		if dbOwned {
			_ = database.CloseDatabase(db)
		}
		return nil, err
	}
	if err := adminOps.SyncLoginEmails(context.Background()); err != nil {
		if dbOwned {
			_ = database.CloseDatabase(db)
		}
		return nil, err
	}

	return &Module{
		cfg:        cfg,
		log:        appLogger,
		metrics:    metrics,
		db:         db,
		dbOwned:    dbOwned,
		jwtManager: jwtManager,
		handlers: http.Handlers{
			AuthHandler:  http.NewAuthHandler(appLogger, authService),
			AdminHandler: http.NewAdminHandler(adminOps, db),
		},
	}, nil
}

// initTokenStore fails closed outside local envs, where a process-local store is never safe.
func initTokenStore(cfg *config.Config, log logger.Logger) (service.TokenStore, error) {
	redisAddr := cfg.Redis.Default.Address
	if redisAddr == "" {
		if !cfg.IsLocal() {
			return nil, fmt.Errorf("auth token store: REDIS_ADDRESS is required in %s", cfg.Environment)
		}
		log.Warn("redis address not configured for auth-svc: using in-memory token store (local only)")
		return service.NewInMemoryTokenStore(), nil
	}
	redisClient := redis.NewClient(&redis.Options{
		Addr:     redisAddr,
		Password: cfg.Redis.Default.Password,
		DB:       cfg.Redis.Default.DB,
	})
	pingCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := redisClient.Ping(pingCtx).Err(); err != nil {
		if !cfg.IsLocal() {
			_ = redisClient.Close()
			return nil, fmt.Errorf("auth token store: redis %s unreachable: %w", redisAddr, err)
		}
		log.Warn("failed to connect to redis for auth token revocation, using in-memory store (local only)",
			logger.String("redis_addr", redisAddr),
			logger.Error(err),
		)
		_ = redisClient.Close()
		return service.NewInMemoryTokenStore(), nil
	}
	log.Info("connected to redis for auth token revocation", logger.String("redis_addr", redisAddr))
	return service.NewTokenStore(redisClient, log), nil
}

func (m *Module) Name() string { return "auth" }

// ServerConfig is how auth-svc serves HTTP when it runs alone.
func (m *Module) ServerConfig() app.Config {
	return app.Config{
		Addr:           ":" + m.cfg.Server.Port,
		ReadBufferSize: m.cfg.Server.ReadBufferSize,
		Logger:         m.log,
		RequestMetrics: m.metrics.Middleware(),
	}
}

func (m *Module) Mount(e *echo.Echo) {
	http.SetupRoutes(e, m.handlers, m.metrics, m.jwtManager, useraccess.Middleware(m.db))
}

// Start is a no-op: auth has no background workers.
func (m *Module) Start(context.Context) error { return nil }

func (m *Module) Stop(context.Context) error {
	if m.dbOwned && m.db != nil {
		return database.CloseDatabase(m.db)
	}
	return nil
}

// newSSOCiphers returns the cipher for tenant SSO secrets (nil without
// DATA_ENCRYPTION_KEY) and the cipher sealing login tickets.
func newSSOCiphers(cfg *config.Config, log logger.Logger) (secretCipher, ticketCipher *security.Cipher, err error) {
	if cfg.Auth.DataEncryptionKey != "" {
		c, err := security.NewCipherFromBase64(cfg.Auth.DataEncryptionKey)
		if err != nil {
			return nil, nil, fmt.Errorf("DATA_ENCRYPTION_KEY: %w", err)
		}
		return c, c, nil
	}

	// Dev only: production refuses to start without the key (see config).
	// Restarting the service invalidates logins that are in progress.
	log.Warn("DATA_ENCRYPTION_KEY not set: using an ephemeral ticket key; encrypted tenant SSO secrets cannot be read")
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, nil, fmt.Errorf("generate ephemeral key: %w", err)
	}
	c, err := security.NewCipher(key)
	return nil, c, err
}
