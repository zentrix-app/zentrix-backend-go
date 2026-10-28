package di

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/config"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/http"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/migration"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/sso"
)

// App holds all application dependencies and the HTTP server.
type App struct {
	Config   *config.Config
	FiberApp *fiber.App
}

// InitApp creates and wires all dependencies manually without code generation.
func InitApp(cfg *config.Config) (*App, func(), error) {
	// 1. Logger
	appLogger := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{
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
	}))

	// 2. Metrics
	metrics := telemetry.NewMetrics("auth_svc")

	// 3. JWT Manager
	jwtManager, err := security.NewJWTManager(security.JWTConfig{
		PrivateKeyPEM: cfg.Auth.JwtPrivateKeyPEM,
		KeyID:         cfg.Auth.JwtKeyId,
		AccessExpiry:  time.Duration(cfg.Auth.AccessTokenExpireMinute) * time.Minute,
		RefreshExpiry: time.Duration(cfg.Auth.RefreshTokenExpireMinute) * time.Minute,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("jwt manager: %w", err)
	}

	// 4. Database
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

	db, err := database.InitDatabase(dbConfig)
	if err != nil {
		return nil, nil, fmt.Errorf("init database: %w", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		_ = database.CloseDatabase(db)
		return nil, nil, fmt.Errorf("get sql db: %w", err)
	}

	// 5. Run Migrations
	if err := migration.Run(context.Background(), sqlDB); err != nil {
		_ = database.CloseDatabase(db)
		return nil, nil, fmt.Errorf("auto migrate: %w", err)
	}

	// 6. Broker SSO (OIDC)
	secretCipher, ticketCipher, err := newSSOCiphers(cfg, appLogger)
	if err != nil {
		_ = database.CloseDatabase(db)
		return nil, nil, err
	}
	ssoClient := sso.NewClient(ticketCipher, sso.Config{
		AllowedRedirectURIs: cfg.Auth.SSO.AllowedRedirectURIs,
		TicketTTL:           time.Duration(cfg.Auth.SSO.TicketTTLMinute) * time.Minute,
		HTTPTimeout:         time.Duration(cfg.Auth.SSO.HTTPTimeoutSecond) * time.Second,
	})

	// 7. Repositories & Services
	userRepo := repository.NewUserRepository(db)
	adminRepo := repository.NewAdminRepository(db)
	ssoRepo := repository.NewSSORepository(db)
	authService := service.NewAuthService(userRepo, adminRepo, ssoRepo, ssoClient, secretCipher, jwtManager, appLogger)

	// 8. Handlers & HTTP App
	authHandler := http.NewAuthHandler(appLogger, authService)
	handlers := http.Handlers{
		AuthHandler: authHandler,
	}

	readBufferSize := cfg.Server.ReadBufferSize
	if readBufferSize <= 0 {
		readBufferSize = 16 * 1024
	}

	app := fiber.New(fiber.Config{
		ReadBufferSize: readBufferSize,
	})
	app.Use(
		middleware.RequestID(),
		metrics.Middleware(),
		middleware.Logger(appLogger),
		middleware.ErrorLogger(appLogger),
		middleware.Recover(appLogger),
		middleware.Context(),
	)

	http.SetupRoutes(app, handlers, metrics, jwtManager)

	cleanup := func() {
		_ = database.CloseDatabase(db)
	}

	return &App{
		Config:   cfg,
		FiberApp: app,
	}, cleanup, nil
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
