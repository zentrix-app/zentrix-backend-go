package main

import (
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
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/config"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/controller"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/service"
)

func main() {
	cfg := config.Load()

	appLogger := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{
		Level:  "info",
		Stdout: true,
		StSkip: 1,
	}))

	appLogger.Info("starting broker adapter service",
		logger.String("port", cfg.Port),
	)

	// 1. Connect to Database (for TradingAccount resolution)
	dbConfig := database.DatabaseConfig{
		Host:            cfg.DBHost,
		Port:            cfg.DBPort,
		User:            cfg.DBUser,
		Password:        cfg.DBPassword,
		DBName:          cfg.DBName,
		SSLMode:         cfg.DBSSLMode,
		MaxOpenConns:    20,
		MaxIdleConns:    5,
		ConnMaxLifetime: time.Hour,
	}

	db, err := database.InitDatabase(dbConfig)
	if err != nil {
		appLogger.Warn("database connection failed (starting in degraded mode)", logger.Error(err))
	} else {
		appLogger.Info("database connected successfully")
		defer func() { _ = database.CloseDatabase(db) }()
	}

	// 2. Initialize Kafka Publisher
	var pub messaging.Publisher
	if len(cfg.KafkaBrokers) > 0 {
		pub = messaging.NewKafkaPublisher(messaging.KafkaPublisherConfig{
			Brokers: cfg.KafkaBrokers,
		})
		defer func() { _ = pub.Close() }()
	}

	// 3. Initialize Services and Controllers
	ingestionSvc := service.NewIngestionService(db, pub, cfg.TradeTopic, cfg.ClawbackTopic, appLogger)
	brokerCtrl := controller.NewBrokerController(ingestionSvc, appLogger)

	// 4. Setup Fiber Server
	app := fiber.New()
	app.Use(
		middleware.RequestID(),
		middleware.Logger(appLogger),
		middleware.ErrorLogger(appLogger),
		middleware.Context(),
	)

	api := app.Group("/api/v1/brokers")
	api.Post("/reports/csv", brokerCtrl.UploadCSVReport)
	api.Post("/webhooks/:broker", brokerCtrl.WebhookIngest)

	app.Get("/health", func(c *fiber.Ctx) error {
		return response.Success(c, fiber.StatusOK, "broker adapter service is healthy", fiber.Map{
			"status":    "UP",
			"timestamp": time.Now().UTC().Format(time.RFC3339),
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
	appLogger.Info("shutting down broker adapter service...")
	_ = app.ShutdownWithTimeout(5 * time.Second)
	appLogger.Info("broker adapter service gracefully exited")
}
