// Package main starts the unified Zentrix Monoservice application,
// hosting auth, wallet, broker, payout, and notification modules in a single process.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/app"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	authModule "github.com/zentrix-app/zentrix-backend-go/services/auth-svc/module"
	brokerModule "github.com/zentrix-app/zentrix-backend-go/services/broker-svc/module"
	notifModule "github.com/zentrix-app/zentrix-backend-go/services/notification-svc/module"
	payoutModule "github.com/zentrix-app/zentrix-backend-go/services/payout-svc/module"
	walletModule "github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/module"
)

func main() {
	// 1. Load environment variables
	if err := godotenv.Load(); err != nil {
		if err := godotenv.Load("../.env"); err != nil {
			_ = godotenv.Load("../../.env")
		}
	}

	// 2. Initialize unified Logger
	logCfg := logger.LoggerConfig{
		Level:  getEnv("LOG_LEVEL", "info"),
		Stdout: true,
		StSkip: 1,
	}
	appLogger := logger.NewZapLogger(logger.InitLogger(logCfg))
	appLogger.Info("initializing Zentrix Modular Monoservice...")

	// 3. Connect shared PostgreSQL pool
	dbConfig := database.DatabaseConfig{
		Host:            getEnv("DB_HOST", "127.0.0.1"),
		Port:            getEnv("DB_PORT", "5433"),
		User:            getEnv("DB_USER", "admin"),
		Password:        getEnv("DB_PASSWORD", "admin123"),
		DBName:          getEnv("DB_NAME", "zentrix"),
		SSLMode:         getEnv("DB_SSLMODE", "disable"),
		MaxOpenConns:    getIntEnv("DB_MAX_OPEN_CONNS", 150),
		MaxIdleConns:    getIntEnv("DB_MAX_IDLE_CONNS", 20),
		ConnMaxLifetime: 1 * time.Hour,
	}

	initCtx, cancelInit := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelInit()

	sharedPool, err := database.InitDatabase(initCtx, dbConfig)
	if err != nil {
		log.Fatalf("failed to connect shared database: %v", err)
	}
	defer func() {
		_ = database.CloseDatabase(sharedPool)
	}()
	appLogger.Info("connected to shared PostgreSQL database",
		logger.String("host", dbConfig.Host),
		logger.String("port", dbConfig.Port),
		logger.String("dbname", dbConfig.DBName),
	)

	// 4. Initialize shared in-memory event bus with synchronous dispatch for reliable outbox delivery
	sharedBus := messaging.NewMemoryBus(appLogger).WithOptions(
		messaging.WithSyncDispatch(true),
		messaging.WithHandlerTimeout(5*time.Second),
	)
	defer func() {
		_ = sharedBus.Close()
	}()
	appLogger.Info("using shared in-memory event bus with synchronous outbox dispatch for inter-module domain events")

	// 5. Initialize all 5 domain modules with shared dependencies
	authMod, err := authModule.New(authModule.WithDatabase(sharedPool))
	if err != nil {
		log.Fatalf("failed to initialize auth module: %v", err)
	}

	walletMod, err := walletModule.New(
		walletModule.WithDatabase(sharedPool),
		walletModule.WithBus(sharedBus, sharedBus),
	)
	if err != nil {
		log.Fatalf("failed to initialize wallet module: %v", err)
	}

	brokerMod, err := brokerModule.New(
		brokerModule.WithDatabase(sharedPool),
		brokerModule.WithPublisher(sharedBus),
	)
	if err != nil {
		log.Fatalf("failed to initialize broker module: %v", err)
	}

	payoutMod, err := payoutModule.New(
		payoutModule.WithDatabase(sharedPool),
		payoutModule.WithBus(sharedBus, sharedBus),
	)
	if err != nil {
		log.Fatalf("failed to initialize payout module: %v", err)
	}

	notifMod, err := notifModule.New(
		notifModule.WithSubscriber(sharedBus),
	)
	if err != nil {
		log.Fatalf("failed to initialize notification module: %v", err)
	}

	// 6. Configure server
	serverPort := getEnv("PORT", getEnv("SERVER_PORT", "8080"))
	if serverPort[0] != ':' {
		serverPort = ":" + serverPort
	}

	cfg := app.Config{
		Addr:            serverPort,
		ReadBufferSize:  16384,
		ShutdownTimeout: 10 * time.Second,
		Logger:          appLogger,
	}

	// 7. Composite module wrapper to inject unified /health endpoint
	monolithHealthWrapper := &healthModuleWrapper{
		pool: sharedPool,
	}

	appLogger.Info("all 5 modules wired successfully, starting server...",
		logger.String("addr", cfg.Addr),
	)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := app.Run(ctx, cfg,
		authMod,
		walletMod,
		brokerMod,
		payoutMod,
		notifMod,
		monolithHealthWrapper,
	); err != nil {
		log.Fatalf("server stopped with error: %v", err)
	}

	appLogger.Info("Zentrix Monoservice gracefully stopped")
}

// healthModuleWrapper provides an authoritative health endpoint for the monolith.
type healthModuleWrapper struct {
	pool *pgxpool.Pool
}

func (h *healthModuleWrapper) Name() string { return "health-gateway" }

func (h *healthModuleWrapper) Mount(e *echo.Echo) {
	e.GET("/health", func(c echo.Context) error {
		if h.pool == nil {
			return c.JSON(http.StatusServiceUnavailable, map[string]any{
				"status":   "DEGRADED",
				"database": "UNAVAILABLE",
				"mode":     "monoservice",
				"time":     time.Now().UTC().Format(time.RFC3339),
			})
		}
		ctx, cancel := context.WithTimeout(c.Request().Context(), 2*time.Second)
		defer cancel()
		dbStatus := "UP"
		if err := h.pool.Ping(ctx); err != nil {
			dbStatus = "DOWN: " + err.Error()
			return c.JSON(http.StatusServiceUnavailable, map[string]any{
				"status":   "DEGRADED",
				"database": dbStatus,
				"mode":     "monoservice",
				"time":     time.Now().UTC().Format(time.RFC3339),
			})
		}
		return c.JSON(http.StatusOK, map[string]any{
			"status":   "UP",
			"database": dbStatus,
			"mode":     "monoservice",
			"modules":  []string{"auth", "wallet", "broker", "payout", "notification"},
			"time":     time.Now().UTC().Format(time.RFC3339),
		})
	})
}

func (h *healthModuleWrapper) Start(context.Context) error { return nil }
func (h *healthModuleWrapper) Stop(context.Context) error  { return nil }

func getEnv(key, defaultVal string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultVal
}

func getIntEnv(key string, defaultVal int) int {
	if val := os.Getenv(key); val != "" {
		if i, err := strconv.Atoi(val); err == nil {
			return i
		}
	}
	return defaultVal
}
