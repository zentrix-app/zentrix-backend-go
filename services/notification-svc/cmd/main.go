package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/config"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/worker"
)

func main() {
	cfg := config.Load()

	appLogger := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{
		Level:  "info",
		Stdout: true,
		StSkip: 1,
	}))

	appLogger.Info("starting notification service",
		logger.String("port", cfg.Port),
		logger.String("email_provider", cfg.EmailProvider),
	)

	// 1. Initialize Email Sender
	var emailSender service.EmailSender
	if cfg.EmailProvider == "smtp" && cfg.SMTPHost != "" && cfg.SMTPUser != "" {
		emailSender = service.NewSMTPEmailSender(
			cfg.SMTPHost,
			cfg.SMTPPort,
			cfg.SMTPUser,
			cfg.SMTPPassword,
			cfg.FromEmail,
			cfg.FromName,
			appLogger,
		)
		appLogger.Info("using SMTP email sender", logger.String("host", cfg.SMTPHost))
	} else {
		emailSender = service.NewMockEmailSender(appLogger)
		appLogger.Info("using Mock in-memory email sender (local/test mode)")
	}

	// 2. Initialize Notification Service
	notifSvc := service.NewNotificationService(emailSender, appLogger)

	// 3. Initialize Kafka Subscriber & Worker
	var sub messaging.Subscriber
	if len(cfg.KafkaBrokers) > 0 {
		sub = messaging.NewKafkaSubscriber(cfg.KafkaBrokers)
	}

	notifWorker := worker.NewNotificationWorker(sub, notifSvc, cfg.KafkaTopic, cfg.KafkaGroupID, appLogger)
	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()

	if err := notifWorker.Start(workerCtx); err != nil {
		appLogger.Warn("failed to start notification worker (Kafka might be offline)", logger.Error(err))
	} else {
		appLogger.Info("notification worker subscribed to Kafka",
			logger.String("topic", cfg.KafkaTopic),
			logger.String("group", cfg.KafkaGroupID),
		)
	}

	// 4. Setup HTTP Server for Healthchecks and Metrics
	app := fiber.New()
	app.Use(
		middleware.RequestID(),
		middleware.Logger(appLogger),
		middleware.ErrorLogger(appLogger),
		middleware.Context(),
	)

	app.Get("/health", func(c *fiber.Ctx) error {
		return response.Success(c, fiber.StatusOK, "notification service is healthy", fiber.Map{
			"status":    "UP",
			"timestamp": time.Now().UTC().Format(time.RFC3339),
			"provider":  cfg.EmailProvider,
		})
	})

	// Graceful shutdown channel
	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, os.Interrupt, syscall.SIGTERM)

	go func() {
		if err := app.Listen(":" + cfg.Port); err != nil {
			appLogger.Info("HTTP server stopped", logger.Error(err))
		}
	}()

	<-shutdown
	appLogger.Info("shutting down notification service...")
	cancelWorker()
	if sub != nil {
		_ = sub.Close()
	}
	_ = app.ShutdownWithTimeout(5 * time.Second)
	appLogger.Info("notification service gracefully exited")
}
