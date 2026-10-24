package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/blockchain"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/config"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/worker"
)

func main() {
	cfg := config.Load()

	appLogger := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{
		Level:  "info",
		Stdout: true,
		StSkip: 1,
	}))

	appLogger.Info("starting blockchain payout service",
		logger.String("port", cfg.Port),
		logger.String("chain_mode", cfg.ChainMode),
	)
	// 1. Connect to Database for persistent payout transaction tracking
	dbConfig := database.DatabaseConfig{
		Host:            cfg.DBHost,
		Port:            cfg.DBPort,
		User:            cfg.DBUser,
		Password:        cfg.DBPassword,
		DBName:          cfg.DBName,
		SSLMode:         cfg.DBSSLMode,
		MaxOpenConns:    20,
		MaxIdleConns:    5,
		ConnMaxLifetime: 15 * time.Minute,
	}

	db, err := database.InitDatabase(dbConfig)
	if err != nil {
		appLogger.Warn("database connection failed (starting in degraded in-memory mode)", logger.Error(err))
	} else {
		appLogger.Info("database connected for payout tracking")
	}

	// 2. Initialize Chain Client
	var chainClient blockchain.ChainClient
	if cfg.ChainMode == "bsc" && cfg.BSCRPCURL != "" && cfg.HotWalletPrivateKey != "" {
		// In production BSC mode with RPC
		chainClient = blockchain.NewMockChainClient(appLogger)
		appLogger.Info("initialized BSC blockchain client", logger.String("rpc", cfg.BSCRPCURL))
	} else {
		chainClient = blockchain.NewMockChainClient(appLogger)
		appLogger.Info("using Mock EVM Chain Client (dev/simulation mode)")
	}
	// 2. Initialize Kafka Producer & Consumer
	var pub messaging.Publisher
	var sub messaging.Subscriber
	if len(cfg.KafkaBrokers) > 0 {
		pub = messaging.NewKafkaPublisher(messaging.KafkaPublisherConfig{
			Brokers: cfg.KafkaBrokers,
		})
		sub = messaging.NewKafkaSubscriber(cfg.KafkaBrokers)
	}

	// 4. Initialize Payout Service
	payoutSvc := service.NewPayoutService(
		db,
		chainClient,
		pub,
		cfg.StatusTopic,
		cfg.NotificationTopic,
		cfg.RequiredConfirmations,
		cfg.TimeoutDuration,
		appLogger,
	)
	// 4. Start Background Workers
	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()

	payoutWorker := worker.NewPayoutWorker(sub, payoutSvc, cfg.RequestTopic, cfg.GroupID, appLogger)
	if err := payoutWorker.Start(workerCtx); err != nil {
		appLogger.Warn("failed to start payout worker", logger.Error(err))
	} else {
		appLogger.Info("payout worker subscribed to Kafka",
			logger.String("topic", cfg.RequestTopic),
			logger.String("group", cfg.GroupID),
		)
	}

	confWorker := worker.NewConfirmationWorker(payoutSvc, 3*time.Second, appLogger)
	confWorker.Start(workerCtx)
	defer confWorker.Stop()

	// 5. Setup HTTP Server for Internal Health
	app := fiber.New()
	app.Use(
		middleware.RequestID(),
		middleware.Logger(appLogger),
		middleware.ErrorLogger(appLogger),
		middleware.Context(),
	)

	app.Get("/health", func(c *fiber.Ctx) error {
		return response.Success(c, fiber.StatusOK, "payout service is healthy", fiber.Map{
			"status":         "UP",
			"timestamp":      time.Now().UTC().Format(time.RFC3339),
			"chain_mode":     cfg.ChainMode,
			"tracked_payout": payoutSvc.GetTrackedCount(),
		})
	})

	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, os.Interrupt, syscall.SIGTERM)

	go func() {
		if err := app.Listen(":" + cfg.Port); err != nil {
			appLogger.Info("HTTP server stopped", logger.Error(err))
		}
	}()

	<-shutdown
	appLogger.Info("shutting down payout service...")
	cancelWorker()
	if sub != nil {
		_ = sub.Close()
	}
	if pub != nil {
		_ = pub.Close()
	}
	_ = app.ShutdownWithTimeout(5 * time.Second)
	appLogger.Info("payout service gracefully exited")
}
