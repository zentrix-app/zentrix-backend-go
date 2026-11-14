// Package module wires payout-svc. It stays a separate process in production because it holds the hot-wallet key.
package module

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/app"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/blockchain"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/config"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/http"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/worker"
)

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

	payoutWorker *worker.PayoutWorker
	outboxWorker *database.OutboxWorker
	confWorker   *worker.ConfirmationWorker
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

// New loads the payout config from the environment and wires every dependency.
func New(opts ...Option) (*Module, error) {
	var opt options
	for _, fn := range opts {
		fn(&opt)
	}

	cfg := config.LoadConfig()
	appLogger := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{
		Level:  cfg.Logger.Level,
		Stdout: cfg.Logger.Stdout,
		StSkip: 1,
	}))
	appLogger.Info("starting blockchain payout service",
		logger.String("port", cfg.Server.Port),
		logger.String("chain_mode", cfg.Blockchain.Mode),
		logger.String("env", cfg.Environment),
	)

	var chainClient blockchain.ChainClient
	if opt.chainClient != nil {
		chainClient = opt.chainClient
		appLogger.Info("using injected ChainClient")
	} else if strings.EqualFold(cfg.Blockchain.Mode, "bsc") {
		var err error
		chainClient, err = blockchain.NewBscChainClient(blockchain.BscConfig{
			RPCURL:              cfg.Blockchain.BSCRPCURL,
			HotWalletPrivateKey: cfg.Blockchain.HotWalletPrivateKey,
			USDTContractAddress: cfg.Blockchain.USDTContractAddress,
			ChainID:             big.NewInt(cfg.Blockchain.ChainID),
		}, appLogger)
		if err != nil {
			return nil, fmt.Errorf("init bsc chain client: %w", err)
		}
		appLogger.Info("using real BSC Chain Client",
			logger.String("rpc_url", cfg.Blockchain.BSCRPCURL),
			logger.String("contract", cfg.Blockchain.USDTContractAddress),
		)
	} else {
		if strings.EqualFold(cfg.Environment, "production") {
			return nil, fmt.Errorf("mock chain mode is forbidden in production environment")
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
	} else if len(cfg.Kafka.Brokers) > 0 {
		pub = messaging.NewKafkaPublisher(messaging.KafkaPublisherConfig{Brokers: cfg.Kafka.Brokers})
		// Payout handling is idempotent, so retry forever instead of dead-lettering a withdrawal.
		subCfg := messaging.DefaultSubscriberConfig()
		subCfg.MaxAttempts = 0
		subCfg.Logger = appLogger
		sub = messaging.NewKafkaSubscriber(cfg.Kafka.Brokers, subCfg)
		busOwned = true
	} else {
		bus := messaging.NewMemoryBus(appLogger)
		pub, sub = bus, bus
		busOwned = true
		appLogger.Info("using in-memory message bus for local/dev mode")
	}

	outboxRepo := database.NewOutboxRepository(pool)
	payoutSvc := service.NewPayoutService(
		repository.NewPayoutRepository(pool),
		outboxRepo,
		chainClient,
		service.Topics{Status: cfg.Kafka.Topics.Status, Notification: cfg.Kafka.Topics.Notification},
		cfg.Blockchain.RequiredConfirmations,
		cfg.Blockchain.TimeoutDuration(),
		appLogger,
	)
	metrics := telemetry.NewMetrics("payout_svc")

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
		payoutWorker: worker.NewPayoutWorker(sub, payoutSvc, cfg.Kafka.Topics.Request, cfg.Kafka.GroupID, appLogger),
		outboxWorker: database.NewOutboxWorker(contracts.ServicePayout, outboxRepo, pub, metrics, appLogger, time.Second),
		confWorker:   worker.NewConfirmationWorker(payoutSvc, 3*time.Second, appLogger),
	}, nil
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
	http.SetupRoutes(e, m.payoutSvc, m.cfg.Blockchain.Mode, m.log, m.jwtManager)
	e.GET("/metrics", m.metrics.Handler)
}

func (m *Module) Start(ctx context.Context) error {
	consumeCtx, cancel := context.WithCancel(ctx)
	m.stopConsume = cancel
	if err := m.payoutWorker.Start(consumeCtx); err != nil {
		m.log.Warn("failed to start payout worker", logger.Error(err))
	} else {
		m.log.Info("payout worker subscribed to message bus",
			logger.String("topic", m.cfg.Kafka.Topics.Request),
			logger.String("group", m.cfg.Kafka.GroupID),
		)
	}
	m.outboxWorker.Start(ctx)
	m.confWorker.Start(ctx)
	return nil
}

// Stop takes no new withdrawals, lets confirmations and the outbox finish their batch, then closes the bus.
func (m *Module) Stop(context.Context) error {
	if m.stopConsume != nil {
		m.stopConsume()
	}
	m.confWorker.Stop()
	m.outboxWorker.Stop()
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
