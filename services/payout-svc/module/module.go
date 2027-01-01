// Package module wires payout-svc. It stays a separate process in production because it holds the hot-wallet key.
package module

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/app"
	coreConfig "github.com/zentrix-app/zentrix-backend-go/pkg/core/config"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/useraccess"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/blockchain"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/config"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/http"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/worker"
)

// vaultLimitsRefresh bounds how long a limit changed by the vault admin goes unnoticed.
const vaultLimitsRefresh = time.Minute

const queuePoll = 5 * time.Second

// minLedgerToken is the shortest PAYOUT_LEDGER_TOKEN accepted.
const minLedgerToken = 32

// Module is the payout bounded context: signing withdrawals and tracking on-chain confirmations.
type Module struct {
	cfg        *config.Config
	log        logger.Logger
	metrics    *telemetry.Metrics
	pool       *pgxpool.Pool
	poolOwned  bool
	busOwned   bool
	pub        messaging.Publisher
	sub        messaging.Subscriber
	jwtManager *security.JWTManager
	payoutSvc  service.PayoutService
	limits     *service.VaultLimits
	deposits   contracts.DepositSource

	payoutWorker *worker.PayoutWorker
	outboxWorker *database.OutboxWorker
	notifyWorker *database.OutboxWorker
	confWorker   *worker.Poller
	queueWorker  *worker.Poller
	stopConsume  context.CancelFunc
}

var _ app.Module = (*Module)(nil)

// Option configures the payout module.
type Option func(*options)

type options struct {
	pool        *pgxpool.Pool
	pub         messaging.Publisher
	sub         messaging.Subscriber
	chainClient blockchain.ChainClient
	metrics     *telemetry.Metrics
	logger      logger.Logger
}

// WithDatabase allows sharing an existing database pool.
func WithDatabase(pool *pgxpool.Pool) Option {
	return func(o *options) {
		o.pool = pool
	}
}

// WithBus allows injecting a shared publisher and subscriber.
func WithBus(pub messaging.Publisher, sub messaging.Subscriber) Option {
	return func(o *options) {
		o.pub = pub
		o.sub = sub
	}
}

// WithChainClient allows injecting a custom or mock ChainClient.
func WithChainClient(client blockchain.ChainClient) Option {
	return func(o *options) {
		o.chainClient = client
	}
}

// WithMetrics allows sharing an existing Prometheus telemetry registry (e.g. in monoservice mode).
func WithMetrics(m *telemetry.Metrics) Option {
	return func(o *options) {
		o.metrics = m
	}
}

// WithLogger allows sharing an existing logger (e.g. in monoservice mode).
func WithLogger(log logger.Logger) Option {
	return func(o *options) {
		o.logger = log
	}
}

// New loads the payout config from the environment and wires every dependency.
func New(opts ...Option) (*Module, error) {
	var opt options
	for _, fn := range opts {
		fn(&opt)
	}

	cfg := config.LoadConfig()
	appLogger := opt.logger
	if appLogger == nil {
		logFormat := "console"
		if !strings.EqualFold(cfg.Environment, "local") && !strings.EqualFold(cfg.Environment, "development") {
			logFormat = "json"
		}
		appLogger = logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{
			Level:  cfg.Logger.Level,
			Stdout: cfg.Logger.Stdout,
			StSkip: 1,
			Format: logFormat,
		}))
	}
	appLogger.Info("starting blockchain payout service",
		logger.String("port", cfg.Server.Port),
		logger.String("chain_mode", cfg.Blockchain.Mode),
		logger.String("env", cfg.Environment),
	)

	if t := cfg.LedgerToken; t != "" && len(t) < minLedgerToken {
		return nil, fmt.Errorf("PAYOUT_LEDGER_TOKEN needs at least %d characters", minLedgerToken)
	}

	configured := service.Limits{MaxPerPayout: cfg.Blockchain.MaxPayout(), Daily: cfg.Blockchain.DailyLimit()}
	limits := service.NewVaultLimits(configured, nil, appLogger)
	var chainClient blockchain.ChainClient
	var deposits contracts.DepositSource
	if opt.chainClient != nil {
		chainClient = opt.chainClient
		appLogger.Info("using injected ChainClient")
	} else if strings.EqualFold(cfg.Blockchain.Mode, "bsc") {
		maxGasWei := new(big.Int).Mul(big.NewInt(cfg.Blockchain.MaxGasPriceGwei), big.NewInt(1_000_000_000))
		bsc, err := blockchain.NewBscChainClient(blockchain.BscConfig{
			RPCURL:                 cfg.Blockchain.BSCRPCURL,
			HotWalletPrivateKey:    cfg.Blockchain.HotWalletPrivateKey,
			USDTContractAddress:    cfg.Blockchain.USDTContractAddress,
			VaultContractAddress:   cfg.Blockchain.VaultContractAddress,
			SanctionsOracleAddress: cfg.Blockchain.SanctionsOracleAddress,
			USDTDecimals:           cfg.Blockchain.USDTDecimals,
			ChainID:                big.NewInt(cfg.Blockchain.ChainID),
			MaxGasPrice:            maxGasWei,
		}, appLogger)
		if err != nil {
			return nil, fmt.Errorf("init bsc chain client: %w", err)
		}
		limits = service.NewVaultLimits(configured, bsc.VaultLimits, appLogger)
		if err := limits.Refresh(context.Background()); err != nil {
			return nil, err
		}
		chainClient = bsc
		if cfg.Blockchain.TreasuryAddress != "" {
			scanner, err := bsc.DepositScanner(blockchain.DepositConfig{
				RPCURL: cfg.Blockchain.SettlementRPCURL, TreasuryAddress: cfg.Blockchain.TreasuryAddress,
				Confirmations: cfg.Blockchain.RequiredConfirmations, ScanBlocks: cfg.Blockchain.SettlementScanBlocks,
			})
			if err != nil {
				return nil, err
			}
			deposits = scanner
			appLogger.Info("reading broker payments to the treasury", logger.String("treasury", cfg.Blockchain.TreasuryAddress),
				logger.String("rpc_url", blockchain.RedactRPCURL(cfg.Blockchain.SettlementRPCURL)))
		}
		appLogger.Info("using real BSC Chain Client",
			logger.String("rpc_url", blockchain.RedactRPCURL(cfg.Blockchain.BSCRPCURL)),
			logger.String("contract", cfg.Blockchain.USDTContractAddress),
			logger.String("vault", cfg.Blockchain.VaultContractAddress),
			logger.String("sanctions_oracle", cfg.Blockchain.SanctionsOracleAddress),
		)
	} else {
		if strings.EqualFold(cfg.Environment, "production") {
			if !coreConfig.GetBool("ALLOW_PREPROD_MOCK", false) {
				return nil, fmt.Errorf("mock chain mode is forbidden in production environment")
			}
			appLogger.Warn("ALLOW_PREPROD_MOCK=true: allowing mock chain mode in production")
		}
		chainClient = blockchain.NewMockChainClient(appLogger)
		appLogger.Info("using Mock EVM Chain Client (dev/simulation mode)")
	}

	jwtManager, err := security.NewVerifierFromEnv()
	if err != nil {
		return nil, fmt.Errorf("init jwt verifier: %w", err)
	}

	var pool *pgxpool.Pool
	var poolOwned bool
	if opt.pool != nil {
		pool = opt.pool
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var err error
		pool, err = database.InitDatabase(ctx, database.DatabaseConfig{
			Host:            cfg.Database.Host,
			Port:            cfg.Database.Port,
			User:            cfg.Database.User,
			Password:        cfg.Database.Password,
			DBName:          cfg.Database.DBName,
			SSLMode:         cfg.Database.SSLMode,
			MaxOpenConns:    cfg.Database.MaxOpenConns,
			MaxIdleConns:    cfg.Database.MaxIdleConns,
			ConnMaxLifetime: time.Duration(cfg.Database.ConnMaxLifetimeMinutes) * time.Minute,
		})
		if err != nil {
			return nil, fmt.Errorf("database connection failed: %w", err)
		}
		poolOwned = true
		appLogger.Info("database connected for payout tracking")
	}

	var pub messaging.Publisher
	var sub messaging.Subscriber
	var busOwned bool
	if opt.pub != nil && opt.sub != nil {
		pub = opt.pub
		sub = opt.sub
	} else {
		bus := messaging.NewMemoryBus(appLogger)
		pub, sub = bus, bus
		busOwned = true
		appLogger.Info("using in-memory message bus")
	}

	metrics := opt.metrics
	if metrics == nil {
		metrics = telemetry.NewMetrics("payout_svc")
	}
	outboxRepo := database.NewOutboxRepository(pool)
	payoutSvc := service.NewPayoutService(
		repository.NewPayoutRepository(pool),
		outboxRepo,
		chainClient,
		service.Topics{Status: cfg.Events.Topics.Status, Notification: cfg.Events.Topics.Notification},
		cfg.Blockchain.RequiredConfirmations,
		cfg.Blockchain.TimeoutDuration(),
		appLogger,
		service.WithLimitsFunc(limits.Current),
		service.WithMetrics(metrics),
	)

	return &Module{
		cfg:          cfg,
		log:          appLogger,
		metrics:      metrics,
		pool:         pool,
		poolOwned:    poolOwned,
		busOwned:     busOwned,
		pub:          pub,
		sub:          sub,
		jwtManager:   jwtManager,
		payoutSvc:    payoutSvc,
		limits:       limits,
		deposits:     deposits,
		payoutWorker: worker.NewPayoutWorker(sub, payoutSvc, cfg.Events.Topics.Request, cfg.Events.GroupID, appLogger),
		outboxWorker: database.NewOutboxWorker(contracts.ServicePayout, outboxRepo, pub, metrics, appLogger, time.Second),
		notifyWorker: database.NewOutboxWorker(service.NotificationOutboxService, outboxRepo, pub, metrics, appLogger, time.Second),
		confWorker:   worker.NewConfirmationWorker(payoutSvc, 3*time.Second, appLogger),
		queueWorker:  worker.NewQueueWorker(payoutSvc, queuePoll, appLogger),
	}, nil
}

// MaxPayoutAmount is the largest gross withdrawal payout-svc will sign right now (config clamped to the vault).
func (m *Module) MaxPayoutAmount() decimal.Decimal { return m.limits.Current().MaxPerPayout }

// RequiredConfirmations is the block depth a payout needs before it is final.
func (m *Module) RequiredConfirmations() int64 { return m.cfg.Blockchain.RequiredConfirmations }

// ScreenAddress tells whether the sanctions oracle lists address; always false while SANCTIONS_ORACLE_ADDRESS is empty.
func (m *Module) ScreenAddress(ctx context.Context, address string) (bool, error) {
	return m.payoutSvc.ScreenAddress(ctx, address)
}

// Deposits reads what brokers pay to the treasury; nil in mock mode and while SETTLEMENT_TREASURY_ADDRESS is empty.
func (m *Module) Deposits() contracts.DepositSource { return m.deposits }

// VaultAvailable is the USDT the vault can still pay.
func (m *Module) VaultAvailable(ctx context.Context) (decimal.Decimal, error) {
	return m.payoutSvc.VaultAvailable(ctx)
}

// CheckRefund tells whether an admin may refund a withdrawal in review; see service.PayoutService.
func (m *Module) CheckRefund(ctx context.Context, withdrawalID uuid.UUID) (contracts.ChainCheck, error) {
	return m.payoutSvc.CheckRefund(ctx, withdrawalID)
}

// CheckPayment tells whether a transaction paid a withdrawal; see service.PayoutService.
func (m *Module) CheckPayment(ctx context.Context, withdrawalID uuid.UUID, txHash string) (contracts.ChainCheck, error) {
	return m.payoutSvc.CheckPayment(ctx, withdrawalID, txHash)
}

func (m *Module) Name() string { return "payout" }

// ServerConfig is how payout-svc serves HTTP. Request metrics are off; /metrics exposes outbox gauges.
func (m *Module) ServerConfig() app.Config {
	return app.Config{
		Addr:           ":" + m.cfg.Server.Port,
		ReadBufferSize: m.cfg.Server.ReadBufferSize,
		Logger:         m.log,
	}
}

func (m *Module) Mount(e *echo.Echo) {
	http.SetupRoutes(e, m.payoutSvc, m.cfg.Blockchain.Mode, m.cfg.LedgerToken, m.log, m.jwtManager, useraccess.Callers(m.pool))
	e.GET("/metrics", m.metrics.Handler)
}

func (m *Module) Start(ctx context.Context) error {
	consumeCtx, cancel := context.WithCancel(ctx)
	m.stopConsume = cancel
	if err := m.payoutWorker.Start(consumeCtx); err != nil {
		m.log.Warn("failed to start payout worker", logger.Error(err))
	} else {
		m.log.Info("payout worker subscribed to message bus",
			logger.String("topic", m.cfg.Events.Topics.Request),
			logger.String("group", m.cfg.Events.GroupID),
		)
	}
	m.outboxWorker.Start(ctx)
	m.notifyWorker.Start(ctx)
	m.confWorker.Start(ctx)
	m.queueWorker.Start(ctx)
	m.limits.Start(ctx, vaultLimitsRefresh)
	return nil
}

// Stop takes no new withdrawals, lets the queued payout being sent, confirmations and the outbox finish their batch, then closes the bus.
func (m *Module) Stop(context.Context) error {
	if m.stopConsume != nil {
		m.stopConsume()
	}
	m.limits.Stop()
	m.queueWorker.Stop()
	m.confWorker.Stop()
	m.outboxWorker.Stop()
	m.notifyWorker.Stop()
	var errs []error
	if m.busOwned {
		if m.sub != nil {
			errs = append(errs, m.sub.Close())
		}
		if m.pub != nil && any(m.pub) != any(m.sub) {
			errs = append(errs, m.pub.Close())
		}
	}
	if m.poolOwned && m.pool != nil {
		errs = append(errs, database.CloseDatabase(m.pool))
	}
	_ = m.log.Sync()
	return errors.Join(errs...)
}
