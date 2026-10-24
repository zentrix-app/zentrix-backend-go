package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/repository/repository_impl"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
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

	app := fiber.New()
	app.Use(
		middleware.RequestID(),
		middleware.Logger(appLogger),
		middleware.ErrorLogger(appLogger),
		middleware.Context(),
		metrics.Middleware(),
	)

	// Health and metrics routes
	app.Get("/health", func(c *fiber.Ctx) error {
		return response.Success(c, fiber.StatusOK, "wallet service healthy", fiber.Map{
			"service": "wallet-svc",
			"status":  "up",
		})
	})
	app.Get("/metrics", metrics.Handler)

	api := app.Group("/api/v1/wallet")
	api.Get("/health", func(c *fiber.Ctx) error {
		return response.Success(c, fiber.StatusOK, "ok", fiber.Map{
			"service": "wallet-svc",
			"status":  "ready",
		})
	})

	if db != nil {
		txManager := repository_impl.NewTransactionManager(db)
		tenantUserRepo := repository_impl.NewTenantUserRepository(db)
		agreementRepo := repository_impl.NewAgreementRepository(db)
		txRepo := repository_impl.NewTransactionRepository(db)
		commRepo := repository_impl.NewCommissionRepository(db)
		walletRepo := repository_impl.NewWalletRepository(db)
		withdrawalRepo := repository_impl.NewWithdrawalRepository(db)

		affiliateSvc := service.NewAffiliateService(txManager, tenantUserRepo, agreementRepo, txRepo, commRepo, walletRepo)
		walletSvc := service.NewWalletService(txManager, walletRepo, withdrawalRepo)

		// Trade ingestion endpoint
		api.Post("/trades/ingest", func(c *fiber.Ctx) error {
			var body struct {
				TenantID              string  `json:"tenant_id"`
				TenantUserID          string  `json:"tenant_user_id"`
				TradingAccountID      string  `json:"trading_account_id"`
				ExternalTransactionID string  `json:"external_transaction_id"`
				Symbol                string  `json:"symbol"`
				Lots                  float64 `json:"lots"`
				CloseTime             string  `json:"close_time"`
				RebateAmount          string  `json:"rebate_amount"`
				RebateCurrency        string  `json:"rebate_currency"`
			}
			if err := c.BodyParser(&body); err != nil {
				return response.BadRequest(c, "invalid request body")
			}
			tID, err := uuid.Parse(body.TenantID)
			if err != nil {
				return response.BadRequest(c, "invalid tenant_id")
			}
			tuID, err := uuid.Parse(body.TenantUserID)
			if err != nil {
				return response.BadRequest(c, "invalid tenant_user_id")
			}
			taID, _ := uuid.Parse(body.TradingAccountID)
			closeTime, err := time.Parse(time.RFC3339, body.CloseTime)
			if err != nil {
				return response.BadRequest(c, "invalid close_time format (RFC3339 required)")
			}
			rebate, err := decimal.NewFromString(body.RebateAmount)
			if err != nil {
				return response.BadRequest(c, "invalid rebate_amount")
			}

			tx, comms, err := affiliateSvc.ProcessTrade(c.UserContext(), service.IngestTradeCommand{
				TenantID:              tID,
				TenantUserID:          tuID,
				TradingAccountID:      taID,
				ExternalTransactionID: body.ExternalTransactionID,
				Symbol:                body.Symbol,
				Lots:                  decimal.NewFromFloat(body.Lots),
				CloseTime:             closeTime,
				RebateAmount:          rebate,
				RebateCurrency:        body.RebateCurrency,
			})
			if err != nil {
				return response.Error(c, fiber.StatusBadRequest, err.Error(), err)
			}
			return response.Success(c, fiber.StatusOK, "trade processed", fiber.Map{
				"transaction": tx,
				"commissions": comms,
			})
		})

		// Balance lookup endpoint
		api.Get("/balances/:tenantId/:tenantUserId", func(c *fiber.Ctx) error {
			tID, err := uuid.Parse(c.Params("tenantId"))
			if err != nil {
				return response.BadRequest(c, "invalid tenantId")
			}
			tuID, err := uuid.Parse(c.Params("tenantUserId"))
			if err != nil {
				return response.BadRequest(c, "invalid tenantUserId")
			}
			wallet, err := walletSvc.GetWallet(c.UserContext(), tID, tuID)
			if err != nil {
				return response.InternalError(c, "get wallet failed", err)
			}
			return response.Success(c, fiber.StatusOK, "wallet balance retrieved", wallet)
		})
	}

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
	}

	log.Println("Wallet service shut down cleanly")
}

func getEnv(key, defaultVal string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultVal
}
