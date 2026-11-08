// @title Zentrix Wallet & Affiliate Service API
// @version 1.0
// @description Microservice Quản lý Sổ cái, Cây Affiliate F0/F1/F2, Giao kèo hoa hồng R1/R2 và Rút tiền BEP-20.
// @BasePath /api/v1/wallet
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and JWT token.
package main

import (
	"context"
	"errors"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/config"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/di"
	"log"
	nethttp "net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func main() {
	cfg := config.LoadConfig()
	port := cfg.Server.Port

	appLogger := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{
		Level:  cfg.Logger.Level,
		Stdout: cfg.Logger.Stdout,
		StSkip: 1,
	}))

	metrics := telemetry.NewMetrics("wallet_svc")

	// Connect to Database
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

	db, err := database.InitDatabase(context.Background(), dbConfig)
	if err != nil {
		appLogger.Warn("database connection failed (service starting in degraded mode)", logger.Error(err))
	} else {
		appLogger.Info("database connected successfully")
		defer func() { _ = database.CloseDatabase(db) }()
	}

	jwtManager, err := security.NewJWTManager(security.JWTConfig{
		PublicKeyPEM: cfg.Auth.JwtPublicKeyPEM,
		KeyID:        cfg.Auth.JwtKeyId,
	})
	if err != nil {
		appLogger.Fatal("init jwt verifier failed", logger.Error(err))
	}

	var pub messaging.Publisher
	var sub messaging.Subscriber
	if len(cfg.Kafka.Brokers) > 0 {
		pub = messaging.NewKafkaPublisher(messaging.KafkaPublisherConfig{
			Brokers: cfg.Kafka.Brokers,
		})
		// Rebate and withdrawal handlers are idempotent and classify permanent errors themselves,
		// so retry forever instead of dead-lettering money events.
		subCfg := messaging.DefaultSubscriberConfig()
		subCfg.MaxAttempts = 0
		subCfg.Logger = appLogger
		sub = messaging.NewKafkaSubscriber(cfg.Kafka.Brokers, subCfg)
		appLogger.Info("connected to Kafka broker", logger.String("brokers", strings.Join(cfg.Kafka.Brokers, ",")))
	} else {
		bus := messaging.NewMemoryBus()
		pub = bus
		sub = bus
		appLogger.Info("using in-memory message bus for local/dev mode")
	}
	defer func() {
		if pub != nil {
			_ = pub.Close()
		}
		if sub != nil {
			_ = sub.Close()
		}
	}()

	appContainer := di.InitApp(db, appLogger, metrics, jwtManager, pub, sub, cfg.Server.ReadBufferSize)
	e := appContainer.Echo

	swaggerURL := "http://localhost:" + port + "/swagger/"
	log.Printf(" Swagger documentation available at: %s", swaggerURL)

	serverErrors := make(chan error, 1)
	go func() {
		log.Printf("Wallet service starting on :%s", port)
		if err := e.Start(":" + port); err != nil && !errors.Is(err, nethttp.ErrServerClosed) {
			serverErrors <- err
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt, syscall.SIGTERM)

	select {
	case err := <-serverErrors:
		if err != nil {
			log.Printf("Server stopped: %v", err)
		}
	case sig := <-quit:
		log.Printf("Shutdown signal: %s", sig.String())
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = e.Shutdown(ctx)
		appContainer.Stop()
	}

	log.Println("Wallet service shut down cleanly")
}
