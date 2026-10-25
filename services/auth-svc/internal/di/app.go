package di

import (
	"context"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/config"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/controller"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/migration"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/service"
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
	jwtManager := security.NewJWTManager(security.JWTConfig{
		SecretKey:     cfg.Auth.SecretKey,
		KeyID:         cfg.Auth.JwtKeyId,
		AccessExpiry:  time.Duration(cfg.Auth.AccessTokenExpireMinute) * time.Minute,
		RefreshExpiry: time.Duration(cfg.Auth.RefreshTokenExpireMinute) * time.Minute,
	})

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

	// 6. Repositories & Services
	userRepo := repository.NewUserRepository(db)
	adminRepo := repository.NewAdminRepository(db)
	authService := service.NewAuthService(userRepo, adminRepo, jwtManager, appLogger)

	// 7. Controllers & HTTP App
	authCtrl := controller.NewAuthController(appLogger, authService)
	controllers := controller.Controllers{
		AuthController: authCtrl,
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
		middleware.Context(),
	)

	controller.SetupRoutes(app, controllers, metrics, jwtManager)

	cleanup := func() {
		_ = database.CloseDatabase(db)
	}

	return &App{
		Config:   cfg,
		FiberApp: app,
	}, cleanup, nil
}
