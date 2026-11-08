// @title Zentrix Notification & Alert Service API
// @version 1.0
// @description Microservice Gửi OTP Email, Biên lai rút tiền on-chain & Alert cảnh báo cho hệ thống Zentrix Affiliate.
// @BasePath /api/v1
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and JWT token.
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	nethttp "net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/redis/go-redis/v9"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/config"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/http"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/idempotency"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/sender"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/worker"
)

func main() {
	// 1. Load 12-factor configuration
	cfg := config.LoadConfig()

	// 2. Initialize Zap structured logger
	appLogger := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{
		Level:  cfg.Logger.Level,
		Stdout: cfg.Logger.Stdout,
		StSkip: 1,
	}))
	defer func() { _ = appLogger.Sync() }()

	appLogger.Info("starting notification service",
		logger.String("port", cfg.Server.Port),
		logger.String("email_provider", cfg.Email.Provider),
		logger.String("env", cfg.Environment),
		logger.Int("workers", cfg.Worker.WorkerCount),
		logger.Int("queue_size", cfg.Worker.QueueSize),
	)

	// 3. Initialize Email Sender (SMTP or Mock)
	var emailSender sender.EmailSender
	if cfg.Email.Provider == "smtp" && cfg.Email.SMTP.Host != "" && cfg.Email.SMTP.User != "" {
		emailSender = sender.NewSMTPEmailSender(
			cfg.Email.SMTP.Host,
			cfg.Email.SMTP.Port,
			cfg.Email.SMTP.User,
			cfg.Email.SMTP.Password,
			cfg.Email.From.Email,
			cfg.Email.From.Name,
			appLogger,
		)
		appLogger.Info("using SMTP email sender",
			logger.String("host", cfg.Email.SMTP.Host),
			logger.String("port", cfg.Email.SMTP.Port),
			logger.String("from", cfg.Email.From.Email),
		)
	} else {
		emailSender = sender.NewMockEmailSender(appLogger)
		appLogger.Info("using Mock in-memory email sender (local/test mode)")
	}

	// 4. Initialize Telegram Sender (HTTP Bot API client or Mock)
	var telegramSender sender.TelegramSender
	if cfg.Telegram.BotToken != "" {
		telegramSender = sender.NewHTTPTelegramSender(cfg.Telegram.BotToken, appLogger)
		appLogger.Info("using HTTP Telegram sender",
			logger.String("admin_chat_id", cfg.Telegram.AdminChatID),
		)
	} else {
		telegramSender = sender.NewMockTelegramSender(appLogger)
		appLogger.Info("using Mock in-memory Telegram sender (no bot token configured)")
	}

	// 5. Initialize Redis Client & Idempotency Deduplicator
	var redisClient *redis.Client
	if cfg.Redis.Enabled && cfg.Redis.Host != "" {
		redisPort := cfg.Redis.Port
		if redisPort == "" {
			redisPort = "6379"
		}
		redisAddr := net.JoinHostPort(cfg.Redis.Host, redisPort)
		redisClient = redis.NewClient(&redis.Options{
			Addr:     redisAddr,
			Password: cfg.Redis.Password,
			DB:       cfg.Redis.DB,
		})

		// Probe Redis connectivity with 2s timeout
		pingCtx, pingCancel := context.WithTimeout(context.Background(), 2*time.Second)
		if err := redisClient.Ping(pingCtx).Err(); err != nil {
			appLogger.Warn("Redis ping check failed; deduplicator will fall back to in-memory",
				logger.String("redis_addr", redisAddr),
				logger.Error(err),
			)
		} else {
			appLogger.Info("connected to Redis for event deduplication",
				logger.String("redis_addr", redisAddr),
				logger.Int("db", cfg.Redis.DB),
			)
		}
		pingCancel()
	} else {
		appLogger.Info("Redis not enabled or unconfigured; using in-memory deduplicator")
	}

	dedupTTL := cfg.Idempotency.TTL
	if dedupTTL <= 0 {
		dedupTTL = idempotency.DefaultTTL
	}
	dedup := idempotency.NewDeduplicator(redisClient, dedupTTL, appLogger)

	// 6. Initialize Core Notification Service
	notifSvc := service.NewNotificationService(
		emailSender,
		telegramSender,
		dedup,
		cfg.Telegram.AdminChatID,
		appLogger,
	)

	// 7. Initialize Kafka Subscriber & Bounded Worker Pool
	var sub messaging.Subscriber
	if len(cfg.Kafka.Brokers) > 0 {
		sub = messaging.NewKafkaSubscriber(cfg.Kafka.Brokers, messaging.SubscriberConfig{
			Logger: appLogger,
		})
	}

	workerCount := cfg.Worker.WorkerCount
	if workerCount <= 0 {
		workerCount = worker.DefaultWorkerCount
	}
	queueSize := cfg.Worker.QueueSize
	if queueSize <= 0 {
		queueSize = worker.DefaultQueueSize
	}

	notifWorker := worker.NewNotificationWorker(
		sub,
		notifSvc,
		cfg.Kafka.Topic,
		cfg.Kafka.GroupID,
		workerCount,
		queueSize,
		appLogger,
	)

	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()

	if err := notifWorker.Start(workerCtx); err != nil {
		appLogger.Warn("failed to start notification worker (Kafka might be offline)", logger.Error(err))
	} else {
		appLogger.Info("notification worker subscribed to Kafka",
			logger.String("topic", cfg.Kafka.Topic),
			logger.String("group", cfg.Kafka.GroupID),
			logger.Int("workers", workerCount),
			logger.Int("queue_size", queueSize),
		)
	}

	// 8. Setup Echo HTTP Server with Admin JWT Middleware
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
	http.SetupRoutes(e, notifSvc, cfg.Email.Provider, appLogger, jwtManager)

	// 9. Start HTTP Server asynchronously
	go func() {
		addr := fmt.Sprintf(":%s", cfg.Server.Port)
		if err := e.Start(addr); err != nil && !errors.Is(err, nethttp.ErrServerClosed) {
			appLogger.Info("HTTP server stopped", logger.Error(err))
		}
	}()

	// 10. Wait for OS termination signals (SIGINT, SIGTERM)
	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, os.Interrupt, syscall.SIGTERM)

	sig := <-shutdown
	appLogger.Info("shutting down notification service...",
		logger.String("signal", sig.String()),
	)

	// 11. Graceful Shutdown Sequence:
	// Phase 1: Ingress HTTP server shutdown
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	if err := e.Shutdown(shutdownCtx); err != nil {
		appLogger.Error("Echo HTTP server shutdown error", logger.Error(err))
	}

	// Phase 2: Cancel worker context
	cancelWorker()

	// Phase 3: Worker pool graceful drain
	notifWorker.Stop()

	// Phase 4: Close Kafka subscriber
	if sub != nil {
		if err := sub.Close(); err != nil {
			appLogger.Error("failed to close Kafka subscriber", logger.Error(err))
		}
	}

	// Phase 5: Close deduplicator
	if dedup != nil {
		if err := dedup.Close(); err != nil {
			appLogger.Error("failed to close deduplicator", logger.Error(err))
		}
	}

	appLogger.Info("notification service gracefully exited")
}
