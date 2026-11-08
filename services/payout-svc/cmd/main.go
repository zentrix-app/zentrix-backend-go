// @title Zentrix Blockchain Payout Service API
// @version 1.0
// @description Microservice Quản lý Hot Wallet, Ký lệnh rút BEP-20 USDT và Đối soát xác nhận 15 block BNB Smart Chain.
// @BasePath /api/v1
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and JWT token.
package main

import (
	"context"
	"errors"
	nethttp "net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/blockchain"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/config"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/http"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/worker"
)

func main() {
	cfg := config.LoadConfig()

	appLogger := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{
		Level:  cfg.Logger.Level,
		Stdout: cfg.Logger.Stdout,
		StSkip: 1,
	}))
	defer func() { _ = appLogger.Sync() }()

	appLogger.Info("starting blockchain payout service",
		logger.String("port", cfg.Server.Port),
		logger.String("chain_mode", cfg.Blockchain.Mode),
		logger.String("env", cfg.Environment),
	)

	// 1. Connect to Database for persistent payout transaction tracking
	dbConfig := database.DatabaseConfig{
		Host:            cfg.Database.Host,
		Port:            cfg.Database.Port,
		User:            cfg.Database.User,
		Password:        cfg.Database.Password,
		DBName:          cfg.Database.DBName,
		SSLMode:         cfg.Database.SSLMode,
		MaxOpenConns:    cfg.Database.MaxOpenConns,
		MaxIdleConns:    cfg.Database.MaxIdleConns,
		ConnMaxLifetime: time.Duration(cfg.Database.ConnMaxLifetimeMinutes) * time.Minute,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := database.InitDatabase(ctx, dbConfig)
	if err != nil {
		appLogger.Fatal("database connection failed", logger.Error(err))
	}
	appLogger.Info("database connected for payout tracking")
	defer func() { _ = database.CloseDatabase(pool) }()

	payoutRepo := repository.NewPayoutRepository(pool)

	// 2. Initialize Chain Client
	// No real BSC client exists yet: refuse "bsc" mode instead of paying through the mock.
	if cfg.Blockchain.Mode != "mock" || strings.EqualFold(cfg.Environment, "production") {
		appLogger.Fatal("no real chain client: only mock mode outside production is supported", logger.String("mode", cfg.Blockchain.Mode))
	}
	var chainClient blockchain.ChainClient = blockchain.NewMockChainClient(appLogger)
	appLogger.Info("using Mock EVM Chain Client (dev/simulation mode)")

	// 3. Initialize Kafka Producer & Consumer
	var pub messaging.Publisher
	var sub messaging.Subscriber
	if len(cfg.Kafka.Brokers) > 0 {
		pub = messaging.NewKafkaPublisher(messaging.KafkaPublisherConfig{
			Brokers: cfg.Kafka.Brokers,
		})
		// Payout handling is idempotent, so retry forever instead of dead-lettering a withdrawal.
		subCfg := messaging.DefaultSubscriberConfig()
		subCfg.MaxAttempts = 0
		subCfg.Logger = appLogger
		sub = messaging.NewKafkaSubscriber(cfg.Kafka.Brokers, subCfg)
	}

	// 4. Initialize Payout Service
	outboxRepo := database.NewOutboxRepository(pool)
	payoutSvc := service.NewPayoutService(
		payoutRepo,
		outboxRepo,
		chainClient,
		service.Topics{Status: cfg.Kafka.Topics.Status, Notification: cfg.Kafka.Topics.Notification},
		cfg.Blockchain.RequiredConfirmations,
		cfg.Blockchain.TimeoutDuration(),
		appLogger,
	)

	// 5. Start Background Workers
	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()

	payoutWorker := worker.NewPayoutWorker(sub, payoutSvc, cfg.Kafka.Topics.Request, cfg.Kafka.GroupID, appLogger)
	if err := payoutWorker.Start(workerCtx); err != nil {
		appLogger.Warn("failed to start payout worker", logger.Error(err))
	} else {
		appLogger.Info("payout worker subscribed to Kafka",
			logger.String("topic", cfg.Kafka.Topics.Request),
			logger.String("group", cfg.Kafka.GroupID),
		)
	}

	metrics := telemetry.NewMetrics("payout_svc")
	outboxWorker := database.NewOutboxWorker(contracts.ServicePayout, outboxRepo, pub, metrics, appLogger, time.Second)
	outboxWorker.Start(workerCtx)

	confWorker := worker.NewConfirmationWorker(payoutSvc, 3*time.Second, appLogger)
	confWorker.Start(workerCtx)

	// 6. Setup Echo Server with routes from internal/http
	e := echo.New()
	e.HideBanner = true
	if cfg.Server.ReadBufferSize > 0 {
		e.Server.MaxHeaderBytes = cfg.Server.ReadBufferSize
	}
	http.SetupMiddlewares(e, appLogger)

	jwtManager, err := security.NewVerifierFromEnv()
	if err != nil {
		appLogger.Fatal("init jwt verifier failed", logger.Error(err))
	}
	http.SetupRoutes(e, payoutSvc, cfg.Blockchain.Mode, appLogger, jwtManager)
	e.GET("/metrics", metrics.Handler)

	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, os.Interrupt, syscall.SIGTERM)

	go func() {
		if err := e.Start(":" + cfg.Server.Port); err != nil && !errors.Is(err, nethttp.ErrServerClosed) {
			appLogger.Info("HTTP server stopped", logger.Error(err))
		}
	}()

	<-shutdown
	appLogger.Info("shutting down payout service...")
	// Stop producers of outbox rows and the outbox publisher before closing Kafka.
	cancelWorker()
	confWorker.Stop()
	outboxWorker.Stop()
	if sub != nil {
		_ = sub.Close()
	}
	if pub != nil {
		_ = pub.Close()
	}
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	_ = e.Shutdown(shutdownCtx)
	appLogger.Info("payout service gracefully exited")
}
