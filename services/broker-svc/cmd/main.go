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
	cfg := config.LoadConfig()

	appLogger := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{
		Level:  cfg.Logger.Level,
		Stdout: cfg.Logger.Stdout,
		StSkip: 1,
	}))

	appLogger.Info("starting broker adapter service",
		logger.String("port", cfg.Server.Port),
		logger.String("env", cfg.Environment),
	)

	// 1. Connect to Database (for TradingAccount resolution)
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

	db, err := database.InitDatabase(dbConfig)
	if err != nil {
		appLogger.Warn("database connection failed (starting in degraded mode)", logger.Error(err))
	} else {
		appLogger.Info("database connected successfully")
		defer func() { _ = database.CloseDatabase(db) }()
	}

	// 2. Initialize Kafka Publisher
	var pub messaging.Publisher
	if len(cfg.Kafka.Brokers) > 0 {
		pub = messaging.NewKafkaPublisher(messaging.KafkaPublisherConfig{
			Brokers: cfg.Kafka.Brokers,
		})
		defer func() { _ = pub.Close() }()
	}

	// 3. Initialize Services and Controllers
	ingestionSvc := service.NewIngestionService(db, pub, cfg.Kafka.Topics.Trade, cfg.Kafka.Topics.Clawback, appLogger)
	brokerCtrl := controller.NewBrokerController(ingestionSvc, appLogger)

	// 4. Setup Fiber Server
	app := fiber.New(fiber.Config{
		ReadBufferSize: cfg.Server.ReadBufferSize,
		BodyLimit:      cfg.Server.BodyLimit,
	})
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
		if err := app.Listen(":" + cfg.Server.Port); err != nil {
			appLogger.Info("HTTP server stopped", logger.Error(err))
		}
	}()

	<-shutdown
	appLogger.Info("shutting down broker adapter service...")
	_ = app.ShutdownWithTimeout(5 * time.Second)
	appLogger.Info("broker adapter service gracefully exited")
}
