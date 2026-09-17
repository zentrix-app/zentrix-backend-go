package di

import (
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/wire"
	// "github.com/redis/go-redis/v9"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/config"
	auditCtrl "github.com/khuongphamduyme-commits/go-core/auth-svc/internal/controller/http/audit"
	authCtrl "github.com/khuongphamduyme-commits/go-core/auth-svc/internal/controller/http/auth"
	emailCtrl "github.com/khuongphamduyme-commits/go-core/auth-svc/internal/controller/http/email"
	invitationCtrl "github.com/khuongphamduyme-commits/go-core/auth-svc/internal/controller/http/invitation"
	memberCtrl "github.com/khuongphamduyme-commits/go-core/auth-svc/internal/controller/http/member"
	rbacCtrl "github.com/khuongphamduyme-commits/go-core/auth-svc/internal/controller/http/rbac"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/controller/http/router"
	workspaceCtrl "github.com/khuongphamduyme-commits/go-core/auth-svc/internal/controller/http/workspace"

	repository_impl "github.com/khuongphamduyme-commits/go-core/auth-svc/internal/domain/repository/repository_impl"

	grpcClient "github.com/khuongphamduyme-commits/go-core/auth-svc/internal/infrastructure/grpc"
	kafkaProducer "github.com/khuongphamduyme-commits/go-core/auth-svc/internal/infrastructure/kafka"
	
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/initialize"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/logic"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/middleware"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/service"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/util"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

var InfrastructureSet = wire.NewSet(
	provideLogger,
	provideAppLogger,
	provideDatabase,
	provideRedisClient,
	provideKafkaProducer,
	provideGrpcAuditClient,
	provideEmailConfig,
	provideFiberApp,
)

var RepositorySet = wire.NewSet(
	repository_impl.NewUserRepository,
	repository_impl.NewEmailRepository,
	repository_impl.NewRedisRepository,
	repository_impl.NewWorkspaceRepository,
	repository_impl.NewMemberRepository,
	repository_impl.NewPermissionRepository,
	repository_impl.NewRoleRepository,
	repository_impl.NewInvitationRepository,
	repository_impl.NewTxManager,
)

var ControllerSet = wire.NewSet(
	authCtrl.NewAuthController,
	emailCtrl.NewEmailController,
	auditCtrl.NewAuditController,
	workspaceCtrl.NewWorkspaceController,
	memberCtrl.NewMemberController,
	rbacCtrl.NewRBACController,
	invitationCtrl.NewInvitationController,
	provideControllers,
)

var ProvideEmailLogic = logic.NewEmailLogic
var ProvideEmailService = service.NewEmailServiceWithLogic

var ProvideAuthLogic = logic.NewAuthLogic
var ProvideAuthService = service.NewAuthService

var ProvideWorkspaceLogic = logic.NewWorkspaceLogic
var ProvideWorkspaceService = service.NewWorkspaceService

var ProvideMemberLogic = logic.NewMemberLogic
var ProvideMemberService = service.NewMemberService

var ProvideRBACLogic = logic.NewRBACLogic
var ProvideRBACService = service.NewRBACService

var ProvideInvitationLogic = logic.NewInvitationLogic
var ProvideInvitationService = service.NewInvitationService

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

func provideDatabase(cfg *config.Config) (*gorm.DB, func(), error) {
	dbConfig := initialize.DatabaseConfig{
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
	db := initialize.InitDatabase(dbConfig)
	cleanup := func() { _ = initialize.CloseDatabase(db) }
	return db, cleanup, nil
}

func provideRedisClient(cfg *config.Config) (*redis.Client, func(), error) {
	redisConfig := initialize.RedisConfig{
		Address:      cfg.Redis.Default.Address,
		Password:     cfg.Redis.Default.Password,
		DB:           cfg.Redis.Default.DB,
		DialTimeout:  cfg.Redis.Default.DialTimeout,
		ReadTimeout:  cfg.Redis.Default.ReadTimeout,
		WriteTimeout: cfg.Redis.Default.WriteTimeout,
		MaxActive:    cfg.Redis.Default.MaxActive,
	}
	client := initialize.InitRedis(redisConfig)
	cleanup := func() { initialize.CloseRedis(client) }
	return client, cleanup, nil
}

func provideKafkaProducer(cfg *config.Config, logger util.Logger) (*kafkaProducer.Producer, func(), error) {
	producerCfg := kafkaProducer.ProducerConfig{
		Brokers:           cfg.Kafka.Brokers,
		RequiredAcks:      cfg.Kafka.RequiredAcks,
		MaxRetry:          cfg.Kafka.MaxRetry,
		TopicActivityLogs: cfg.Kafka.Topics.ActivityLogs,
	}
	producer, err := kafkaProducer.NewProducer(producerCfg, logger)
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = producer.Close() }
	return producer, cleanup, nil
}

func provideGrpcAuditClient(logger util.Logger) (grpcClient.AuditClient, func(), error) {
	// Address could be pulled from config. We'll use a hardcoded value or os.Getenv for simplicity
	// Alternatively, assuming es-svc is reachable at es-svc:50051 via docker-compose DNS
	address := "es-svc:50051"
	client, err := grpcClient.NewAuditClient(address, logger)
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = client.Close() }
	return client, cleanup, nil
}

func provideEmailConfig(cfg *config.Config) config.EmailConfig {
	return cfg.Email
}

func provideControllers(
	auth authCtrl.AuthControllerInterface,
	email emailCtrl.EmailControllerInterface,
	audit auditCtrl.AuditControllerInterface,
	workspace workspaceCtrl.WorkspaceController,
	member memberCtrl.MemberController,
	rbac rbacCtrl.RBACController,
	invitation invitationCtrl.InvitationController,
) router.Controllers {
	return router.Controllers{
		AuthController:       auth,
		EmailController:      email,
		AuditController:      audit,
		WorkspaceController:  workspace,
		MemberController:     member,
		RBACController:       rbac,
		InvitationController: invitation,
	}
}

func provideFiberApp(logger util.Logger, controllers router.Controllers) *fiber.App {
	app := fiber.New()
	app.Use(
		middleware.RequestIDMiddleware(),
		middleware.LoggerMiddleware(logger),
		middleware.ErrorLoggerMiddleware(logger),
		middleware.ContextMiddleware(),
	)
	router.SetupRouters(app, controllers)
	return app
}

func NewApp(cfg *config.Config, fiberApp *fiber.App) *App {
	return &App{
		Config:   cfg,
		FiberApp: fiberApp,
	}
}
