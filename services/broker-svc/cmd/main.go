// @title Zentrix Broker Ingestion Service API
// @version 1.0
// @description Microservice Ingestion & Adapter tiếp nhận báo cáo sàn (MT4/MT5 CSV & Webhooks) cho hệ thống Zentrix Affiliate.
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
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/config"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/http"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/service"
)

func main() {
	cfg := config.LoadConfig()

	appLogger := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{
		Level:  cfg.Logger.Level,
		Stdout: cfg.Logger.Stdout,
		StSkip: 1,
	}))
	defer func() { _ = appLogger.Sync() }()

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

	// Without the database no account can be resolved, so do not start half-working.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := database.InitDatabase(ctx, dbConfig)
	if err != nil {
		appLogger.Fatal("database connection failed", logger.Error(err))
	}
	appLogger.Info("database connected successfully")
	defer func() { _ = database.CloseDatabase(pool) }()

	// 2. Initialize Kafka Publisher
	var pub messaging.Publisher
	if len(cfg.Kafka.Brokers) > 0 {
		pub = messaging.NewKafkaPublisher(messaging.KafkaPublisherConfig{
			Brokers: cfg.Kafka.Brokers,
		})
		defer func() { _ = pub.Close() }()
	}

	// 3. Initialize Services and Handlers
	processor := service.NewProcessor(repository.NewStore(pool), pub, appLogger)

	sources := make(map[string]service.StatementSource, len(cfg.Statements))
	for code, s := range cfg.Statements {
		sources[code] = service.StatementSource{Code: code, TenantID: s.TenantID, URL: s.URL, Token: s.Token}
	}
	puller := &service.StatementPuller{
		Sources:     sources,
		Fetcher:     service.HTTPFetcher{},
		Processor:   processor,
		PullHourUTC: cfg.StatementPullHourUTC,
		Logger:      appLogger,
	}
	brokerHandler := http.NewBrokerHandler(processor, puller, cfg.Tenants, appLogger)

	// Pull direction: yesterday's statement of every source, once a day.
	pullCtx, stopPull := context.WithCancel(context.Background())
	defer stopPull()
	if len(sources) == 0 {
		appLogger.Warn("BROKER_STATEMENT_SOURCES is empty: no daily statement will be pulled")
	}
	go puller.Run(pullCtx, 15*time.Minute)

	// 4. Setup Echo Server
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
	if len(cfg.Webhooks) == 0 {
		appLogger.Warn("BROKER_WEBHOOK_SECRETS is empty: every broker webhook will be rejected")
	}
	http.SetupRoutes(e, brokerHandler, appLogger, jwtManager, cfg.Webhooks)

	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, os.Interrupt, syscall.SIGTERM)

	go func() {
		if err := e.Start(":" + cfg.Server.Port); err != nil && !errors.Is(err, nethttp.ErrServerClosed) {
			appLogger.Info("HTTP server stopped", logger.Error(err))
		}
	}()

	<-shutdown
	appLogger.Info("shutting down broker adapter service...")
	stopPull()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	_ = e.Shutdown(shutdownCtx)
	appLogger.Info("broker adapter service gracefully exited")
}
