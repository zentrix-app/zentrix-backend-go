// @title Zentrix Wallet & Affiliate Service API
// @version 1.0
// @description Microservice Quản lý Sổ cái, Cây Affiliate F0/F1/F2, Giao kèo hoa hồng R1/R2 và Rút tiền BEP-20.
// @host localhost:8081
// @BasePath /api/v1/wallet
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and JWT token.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/di"
)

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8081"
	}

	appLogger := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{
		Level:  "info",
		Stdout: true,
		StSkip: 1,
	}))

	metrics := telemetry.NewMetrics("wallet_svc")

	// Connect to Database
	dbConfig := database.DatabaseConfig{
		Host:            getEnv("DB_HOST", "localhost"),
		Port:            getEnv("DB_PORT", "5433"),
		User:            getEnv("DB_USER", "admin"),
		Password:        getEnv("DB_PASSWORD", "admin123"),
		DBName:          getEnv("DB_NAME", "auth-service"),
		SSLMode:         getEnv("DB_SSLMODE", "disable"),
		MaxOpenConns:    25,
		MaxIdleConns:    5,
		ConnMaxLifetime: 5 * time.Minute,
	}

	db, err := database.InitDatabase(dbConfig)
	if err != nil {
		appLogger.Warn("database connection failed (service starting in degraded mode)", logger.Error(err))
	} else {
		appLogger.Info("database connected successfully")
		defer func() { _ = database.CloseDatabase(db) }()
	}

	jwtSecret := os.Getenv("AUTH_JWT_SECRET")
	var jwtManager *security.JWTManager
	if jwtSecret != "" {
		jwtManager = security.NewJWTManager(security.JWTConfig{
			SecretKey: jwtSecret,
			KeyID:     getEnv("AUTH_JWT_KEY_ID", "zentrix-key"),
		})
	}

	kafkaBrokers := getEnv("KAFKA_BROKERS", "")
	var pub messaging.Publisher
	var sub messaging.Subscriber
	if kafkaBrokers != "" {
		brokers := strings.Split(kafkaBrokers, ",")
		pub = messaging.NewKafkaPublisher(messaging.KafkaPublisherConfig{
			Brokers: brokers,
		})
		sub = messaging.NewKafkaSubscriber(brokers)
		appLogger.Info("connected to Kafka broker", logger.String("brokers", kafkaBrokers))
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

	appContainer := di.InitApp(db, appLogger, metrics, jwtManager, pub, sub)
	app := appContainer.Fiber

	swaggerURL := "http://localhost:" + port + "/swagger/"
	log.Printf(" Swagger documentation available at: %s", swaggerURL)

	serverErrors := make(chan error, 1)
	go func() {
		log.Printf("Wallet service starting on :%s", port)
		serverErrors <- app.Listen(":" + port)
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
		_ = app.ShutdownWithContext(ctx)
		appContainer.Stop()
	}

	log.Println("Wallet service shut down cleanly")
}

func getEnv(key, defaultVal string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultVal
}
