package di

import (
	"context"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/wire"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/config"
	authCtrl "github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/controller/auth"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/controller/routes"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/domain/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/migration"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/observability"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"gorm.io/gorm"
)

var InfrastructureSet = wire.NewSet(
	provideLogger,
	provideJWTManager,
	provideDatabase,
	provideMetrics,
	provideFiberApp,
)

var RepositorySet = wire.NewSet(
	repository.NewUserRepository,
	repository.NewAdminRepository,
)

var ServiceSet = wire.NewSet(
	service.NewAuthService,
)

var ControllerSet = wire.NewSet(
	authCtrl.NewAuthController,
	provideControllers,
)

func provideLogger(cfg *config.Config) logger.Logger {
	return logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{
		Path:   "./log/",
		File:   "app.log",
		Level:  cfg.Logger.Level,
		Stdout: cfg.Logger.Stdout,
		StSkip: 1,
	}))
}

func provideJWTManager(cfg *config.Config) *security.JWTManager {
	return security.NewJWTManager(security.JWTConfig{
		SecretKey:     cfg.Auth.SecretKey,
		KeyID:         cfg.Auth.JwtKeyId,
		AccessExpiry:  time.Duration(cfg.Auth.AccessTokenExpireMinute) * time.Minute,
		RefreshExpiry: time.Duration(cfg.Auth.RefreshTokenExpireMinute) * time.Minute,
	})
}

func provideMetrics() *observability.Metrics {
	return observability.NewMetrics()
}

func provideDatabase(cfg *config.Config) (*gorm.DB, func(), error) {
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

	if err := migration.Run(context.Background(), sqlDB); err != nil {
		_ = database.CloseDatabase(db)
		return nil, nil, fmt.Errorf("auto migrate: %w", err)
	}

	if err := repository.SeedDemoUser(db); err != nil {
		_ = database.CloseDatabase(db)
		return nil, nil, fmt.Errorf("seed demo user: %w", err)
	}

	cleanup := func() {
		_ = database.CloseDatabase(db)
	}
	return db, cleanup, nil
}

func provideControllers(auth *authCtrl.AuthController) routes.Controllers {
	return routes.Controllers{
		AuthController: auth,
	}
}

func provideFiberApp(log logger.Logger, metrics *observability.Metrics, jwtManager *security.JWTManager, controllers routes.Controllers) *fiber.App {
	app := fiber.New()
	app.Use(
		middleware.RequestID(),
		metrics.Middleware(),
		middleware.Logger(log),
		middleware.ErrorLogger(log),
		middleware.Context(),
	)
	routes.SetupRoutes(app, controllers, metrics, jwtManager)
	return app
}

func NewApp(cfg *config.Config, fiberApp *fiber.App) *App {
	return &App{
		Config:   cfg,
		FiberApp: fiberApp,
	}
}
