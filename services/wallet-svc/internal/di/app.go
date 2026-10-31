package di

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/config"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/http"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/worker"
	"gorm.io/gorm"
)

type App struct {
	Config           *config.Config
	Fiber            *fiber.App
	DB               *gorm.DB
	OutboxWorker     *database.OutboxWorker
	TradeWorker      *worker.TradeIngestionWorker
	WithdrawalWorker *worker.WithdrawalStatusWorker
}

func (a *App) Stop() {
	if a.OutboxWorker != nil {
		a.OutboxWorker.Stop()
	}
	if a.WithdrawalWorker != nil {
		a.WithdrawalWorker.Stop()
	}
}
func InitApp(cfg *config.Config, dbOverride ...*gorm.DB) (*App, func(), error) {
	// 1. Logger
	appLogger := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{
		Level:  cfg.Logger.Level,
		Stdout: cfg.Logger.Stdout,
		StSkip: 1,
	}))

	// 2. Metrics
	metrics := telemetry.NewMetrics("wallet_svc")

	// 3. Database connection
	var db *gorm.DB
	var dbErr error
	if len(dbOverride) > 0 && dbOverride[0] != nil {
		db = dbOverride[0]
	} else {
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
		db, dbErr = database.InitDatabase(dbConfig)
		if dbErr != nil {
			appLogger.Warn("database connection failed (service starting in degraded mode)", logger.Error(dbErr))
		} else {
			appLogger.Info("database connected successfully")
		}
	}

	// 4. JWT Verifier
	jwtManager, err := security.NewJWTManager(security.JWTConfig{
		PublicKeyPEM: cfg.Auth.JwtPublicKeyPEM,
		KeyID:        cfg.Auth.JwtKeyId,
	})
	if err != nil {
		if db != nil && len(dbOverride) == 0 {
			_ = database.CloseDatabase(db)
		}
		return nil, nil, fmt.Errorf("init jwt verifier: %w", err)
	}

	// 5. Messaging (Kafka or In-Memory Bus)
	var pub messaging.Publisher
	var sub messaging.Subscriber
	if len(cfg.Kafka.Brokers) > 0 {
		pub = messaging.NewKafkaPublisher(messaging.KafkaPublisherConfig{
			Brokers: cfg.Kafka.Brokers,
		})
		sub = messaging.NewKafkaSubscriber(cfg.Kafka.Brokers)
		appLogger.Info("connected to Kafka broker", logger.String("brokers", strings.Join(cfg.Kafka.Brokers, ",")))
	} else {
		bus := messaging.NewMemoryBus()
		pub = bus
		sub = bus
		appLogger.Info("using in-memory message bus for local/dev mode")
	}

	// 6. HTTP Server (Fiber)
	bufferSize := 16 * 1024
	if cfg.Server.ReadBufferSize > 0 {
		bufferSize = cfg.Server.ReadBufferSize
	} else if rbs := os.Getenv("READ_BUFFER_SIZE"); rbs != "" {
		if val, err := strconv.Atoi(rbs); err == nil && val > 0 {
			bufferSize = val
		}
	}

	app := fiber.New(fiber.Config{
		ReadBufferSize: bufferSize,
	})
	app.Use(
		middleware.RequestID(),
		middleware.Logger(appLogger),
		middleware.ErrorLogger(appLogger),
		middleware.Recover(appLogger),
		middleware.Context(),
	)
	if metrics != nil {
		app.Use(metrics.Middleware())
	}

	var outboxWorker *database.OutboxWorker
	var tradeWorker *worker.TradeIngestionWorker
	var withdrawalWorker *worker.WithdrawalStatusWorker

	if db != nil {
		// Repositories
		txManager := repository.NewTransactionManager(db)
		tenantUserRepo := repository.NewTenantUserRepository(db)
		agreementRepo := repository.NewAgreementRepository(db)
		txRepo := repository.NewTransactionRepository(db)
		commRepo := repository.NewCommissionRepository(db)
		walletRepo := repository.NewWalletRepository(db)
		withdrawalRepo := repository.NewWithdrawalRepository(db)
		userWalletRepo := repository.NewUserWalletRepository(db)
		walletOtpRepo := repository.NewWalletOtpRepository(db)
		userRepo := repository.NewUserRepository(db)

		// Services
		affiliateSvc := service.NewAffiliateService(txManager, tenantUserRepo, agreementRepo, txRepo, commRepo, walletRepo)
		walletSvc := service.NewWalletService(txManager, walletRepo, withdrawalRepo, userWalletRepo, tenantUserRepo, userRepo, pub)
		treeSvc := service.NewTreeService(txManager, tenantUserRepo)
		agreementSvc := service.NewAgreementService(txManager, tenantUserRepo, agreementRepo)
		payoutWalletSvc := service.NewPayoutWalletService(txManager, userWalletRepo, walletOtpRepo, tenantUserRepo, userRepo, pub)

		// Handlers
		h := http.Handlers{
			TradeHandler:      http.NewTradeHandler(appLogger, affiliateSvc),
			TreeHandler:       http.NewTreeHandler(appLogger, treeSvc),
			AgreementHandler:  http.NewAgreementHandler(appLogger, agreementSvc),
			WalletHandler:     http.NewWalletHandler(appLogger, walletSvc, payoutWalletSvc),
			WithdrawalHandler: http.NewWithdrawalHandler(appLogger, walletSvc),
		}

		http.SetupRoutes(app, h, metrics, jwtManager, tenantUserRepo, cfg)

		// Start background workers
		outboxRepo := database.NewOutboxRepository(db)
		outboxWorker = database.NewOutboxWorker("wallet_svc", outboxRepo, pub, metrics, appLogger, 3*time.Second)
		outboxWorker.Start(context.Background())

		tradeWorker = worker.NewTradeIngestionWorker(sub, affiliateSvc, appLogger)
		_ = tradeWorker.Start(context.Background())

		withdrawalWorker = worker.NewWithdrawalStatusWorker(sub, walletSvc, db, appLogger)
		_ = withdrawalWorker.Start(context.Background())
	} else {
		app.Get("/health", func(c *fiber.Ctx) error {
			return response.Success(c, fiber.StatusOK, "degraded", fiber.Map{
				"service":  "wallet-svc",
				"status":   "degraded",
				"database": "disconnected",
			})
		})
	}

	appContainer := &App{
		Config:           cfg,
		Fiber:            app,
		DB:               db,
		OutboxWorker:     outboxWorker,
		TradeWorker:      tradeWorker,
		WithdrawalWorker: withdrawalWorker,
	}

	cleanup := func() {
		appContainer.Stop()
		if pub != nil {
			_ = pub.Close()
		}
		if sub != nil {
			_ = sub.Close()
		}
		if db != nil && len(dbOverride) == 0 {
			_ = database.CloseDatabase(db)
		}
	}

	return appContainer, cleanup, nil
}
