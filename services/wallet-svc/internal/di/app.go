package di

import (
	"context"
	"os"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/http"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/worker"
)

type App struct {
	Echo             *echo.Echo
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
	if a.TradeWorker != nil {
		a.TradeWorker.Stop()
	}
}

func InitApp(
	db *pgxpool.Pool,
	appLogger logger.Logger,
	metrics *telemetry.Metrics,
	jwtManager *security.JWTManager,
	pub messaging.Publisher,
	sub messaging.Subscriber,
	readBufferSize ...int,
) *App {
	bufferSize := 16 * 1024
	if len(readBufferSize) > 0 && readBufferSize[0] > 0 {
		bufferSize = readBufferSize[0]
	} else if rbs := os.Getenv("READ_BUFFER_SIZE"); rbs != "" {
		if val, err := strconv.Atoi(rbs); err == nil && val > 0 {
			bufferSize = val
		}
	}

	e := echo.New()
	e.HideBanner = true
	if bufferSize > 0 {
		e.Server.MaxHeaderBytes = bufferSize
	}
	e.Use(
		middleware.RequestID(),
		middleware.Logger(appLogger),
		middleware.ErrorLogger(appLogger),
		middleware.Recover(appLogger),
		middleware.Context(),
	)
	if metrics != nil {
		e.Use(metrics.Middleware())
	}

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
		outboxRepo := database.NewOutboxRepository(db)

		// Services
		affiliateSvc := service.NewAffiliateService(txManager, tenantUserRepo, agreementRepo, txRepo, commRepo, walletRepo)
		walletSvc := service.NewWalletService(txManager, walletRepo, withdrawalRepo, userWalletRepo, tenantUserRepo, userRepo, pub, outboxRepo)
		treeSvc := service.NewTreeService(txManager, tenantUserRepo)
		agreementSvc := service.NewAgreementService(txManager, tenantUserRepo, agreementRepo)
		payoutWalletSvc := service.NewPayoutWalletService(txManager, userWalletRepo, walletOtpRepo, tenantUserRepo, userRepo, pub, outboxRepo)

		// Handlers
		h := http.Handlers{
			TradeHandler:      http.NewTradeHandler(appLogger, affiliateSvc),
			TreeHandler:       http.NewTreeHandler(appLogger, treeSvc),
			AgreementHandler:  http.NewAgreementHandler(appLogger, agreementSvc),
			WalletHandler:     http.NewWalletHandler(appLogger, walletSvc, payoutWalletSvc),
			WithdrawalHandler: http.NewWithdrawalHandler(appLogger, walletSvc),
		}

		http.SetupRoutes(e, h, metrics, jwtManager, tenantUserRepo)

		// Start background workers
		outboxWorker := database.NewOutboxWorker("wallet_svc", outboxRepo, pub, metrics, appLogger, 1*time.Second)
		outboxWorker.Start(context.Background())

		tradeWorker := worker.NewTradeIngestionWorker(sub, affiliateSvc, appLogger)
		_ = tradeWorker.Start(context.Background())

		withdrawalWorker := worker.NewWithdrawalStatusWorker(sub, walletSvc, appLogger)
		_ = withdrawalWorker.Start(context.Background())

		return &App{
			Echo:             e,
			OutboxWorker:     outboxWorker,
			TradeWorker:      tradeWorker,
			WithdrawalWorker: withdrawalWorker,
		}
	}

	return &App{Echo: e}
}
