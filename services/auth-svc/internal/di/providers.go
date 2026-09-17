package di

import (
	"github.com/gofiber/fiber/v2"
	"github.com/google/wire"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/config"
	authCtrl "github.com/khuongphamduyme-commits/go-core/auth-svc/internal/controller/auth"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/controller/routes"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/domain/repository/repository_impl"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/initialize"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/logic"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/middleware"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/service"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/util"
	"go.uber.org/zap"
)

var InfrastructureSet = wire.NewSet(
	provideLogger,
	provideAppLogger,
	provideFiberApp,
)

var RepositorySet = wire.NewSet(
	repository_impl.NewUserRepository,
)

var LogicSet = wire.NewSet(
	logic.NewAuthLogic,
)

var ServiceSet = wire.NewSet(
	service.NewAuthService,
)

var ControllerSet = wire.NewSet(
	authCtrl.NewAuthController,
	provideControllers,
)

func provideLogger(cfg *config.Config) *zap.Logger {
	loggerConfig := initialize.LoggerConfig{
		Path:   "./log/",
		File:   "app.log",
		Level:  cfg.Logger.Level,
		Stdout: cfg.Logger.Stdout,
		StSkip: 1,
	}
	return initialize.InitLogger(loggerConfig)
}

func provideAppLogger(logger *zap.Logger) util.Logger {
	return util.NewZapLogger(logger)
}

func provideControllers(auth authCtrl.AuthControllerInterface) routes.Controllers {
	return routes.Controllers{
		AuthController: auth,
	}
}

func provideFiberApp(logger util.Logger, controllers routes.Controllers) *fiber.App {
	app := fiber.New()
	app.Use(
		middleware.RequestIDMiddleware(),
		middleware.LoggerMiddleware(logger),
		middleware.ErrorLoggerMiddleware(logger),
		middleware.ContextMiddleware(),
	)
	routes.SetupRoutes(app, controllers)
	return app
}

func NewApp(cfg *config.Config, fiberApp *fiber.App) *App {
	return &App{
		Config:   cfg,
		FiberApp: fiberApp,
	}
}
