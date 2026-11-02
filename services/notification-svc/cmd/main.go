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
	nethttp "net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/config"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/http"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/worker"
)

func main() {
	cfg := config.LoadConfig()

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
	)

	// 1. Initialize Email Sender
	var emailSender service.EmailSender
	if cfg.Email.Provider == "smtp" && cfg.Email.SMTP.Host != "" && cfg.Email.SMTP.User != "" {
		emailSender = service.NewSMTPEmailSender(
			cfg.Email.SMTP.Host,
			cfg.Email.SMTP.Port,
			cfg.Email.SMTP.User,
			cfg.Email.SMTP.Password,
			cfg.Email.From.Email,
			cfg.Email.From.Name,
			appLogger,
		)
		appLogger.Info("using SMTP email sender", logger.String("host", cfg.Email.SMTP.Host))
	} else {
		emailSender = service.NewMockEmailSender(appLogger)
		appLogger.Info("using Mock in-memory email sender (local/test mode)")
	}

	// 2. Initialize Notification Service
	notifSvc := service.NewNotificationService(emailSender, appLogger)

	// 3. Initialize Kafka Subscriber & Worker
	var sub messaging.Subscriber
	if len(cfg.Kafka.Brokers) > 0 {
		sub = messaging.NewKafkaSubscriber(cfg.Kafka.Brokers)
	}

	notifWorker := worker.NewNotificationWorker(sub, notifSvc, cfg.Kafka.Topic, cfg.Kafka.GroupID, appLogger)
	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()

	if err := notifWorker.Start(workerCtx); err != nil {
		appLogger.Warn("failed to start notification worker (Kafka might be offline)", logger.Error(err))
	} else {
		appLogger.Info("notification worker subscribed to Kafka",
			logger.String("topic", cfg.Kafka.Topic),
			logger.String("group", cfg.Kafka.GroupID),
		)
	}

	// 4. Setup Echo Server with routes from internal/http
	e := echo.New()
	e.HideBanner = true
	if cfg.Server.ReadBufferSize > 0 {
		e.Server.MaxHeaderBytes = cfg.Server.ReadBufferSize
	}

	jwtManager, err := security.NewVerifierFromEnv()
	if err != nil {
		appLogger.Fatal("init jwt verifier failed", logger.Error(err))
	}
	http.SetupRoutes(e, notifSvc, cfg.Email.Provider, appLogger, jwtManager)

	// Graceful shutdown channel
	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, os.Interrupt, syscall.SIGTERM)

	go func() {
		if err := e.Start(":" + cfg.Server.Port); err != nil && !errors.Is(err, nethttp.ErrServerClosed) {
			appLogger.Info("HTTP server stopped", logger.Error(err))
		}
	}()

	<-shutdown
	appLogger.Info("shutting down notification service...")
	cancelWorker()
	if sub != nil {
		_ = sub.Close()
	}
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	_ = e.Shutdown(shutdownCtx)
	appLogger.Info("notification service gracefully exited")
}
