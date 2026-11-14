// Package module wires broker-svc so it runs as its own binary or inside a combined one.
package module

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/app"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/config"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/http"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/service"
)

// Module is the broker ingestion bounded context: webhooks, statements and rebate events.
type Module struct {
	cfg          *config.Config
	log          logger.Logger
	pool         *pgxpool.Pool
	poolOwned    bool
	pub          messaging.Publisher
	pubOwned     bool
	jwtManager   *security.JWTManager
	handler      *http.BrokerHandler
	puller       *service.StatementPuller
	outboxWorker *database.OutboxWorker

	stopPull context.CancelFunc
	pullDone chan struct{}
}

var _ app.Module = (*Module)(nil)

// Option configures the broker module.
type Option func(*options)

type options struct {
	pool *pgxpool.Pool
	pub  messaging.Publisher
}

// WithDatabase allows sharing an existing database pool.
func WithDatabase(pool *pgxpool.Pool) Option {
	return func(o *options) {
		o.pool = pool
	}
}

// WithPublisher allows injecting a shared publisher.
func WithPublisher(pub messaging.Publisher) Option {
	return func(o *options) {
		o.pub = pub
	}
}

// New loads the broker config from the environment and wires every dependency.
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
	appLogger.Info("starting broker adapter service",
		logger.String("port", cfg.Server.Port),
		logger.String("env", cfg.Environment),
	)

	jwtManager, err := security.NewVerifierFromEnv()
	if err != nil {
		return nil, fmt.Errorf("init jwt verifier: %w", err)
	}

	var pool *pgxpool.Pool
	var poolOwned bool
	if opt.pool != nil {
		pool = opt.pool
	} else {
		// Without the database no account can be resolved, so do not start half-working.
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
		appLogger.Info("database connected successfully")
	}

	var pub messaging.Publisher
	var pubOwned bool
	if opt.pub != nil {
		pub = opt.pub
	} else if len(cfg.Kafka.Brokers) > 0 {
		pub = messaging.NewKafkaPublisher(messaging.KafkaPublisherConfig{Brokers: cfg.Kafka.Brokers})
		pubOwned = true
	} else {
		pub = messaging.NewMemoryBus(appLogger)
		pubOwned = true
	}

	var outboxWorker *database.OutboxWorker
	var procOpts []service.ProcessorOption
	if pool != nil {
		outboxRepo := database.NewOutboxRepository(pool)
		procOpts = append(procOpts, service.WithOutbox(outboxRepo))
		outboxWorker = database.NewOutboxWorker(contracts.ServiceBroker, outboxRepo, pub, nil, appLogger, 1*time.Second)
	}

	processor := service.NewProcessor(repository.NewStore(pool), pub, appLogger, procOpts...)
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
	if len(sources) == 0 {
		appLogger.Warn("BROKER_STATEMENT_SOURCES is empty: no daily statement will be pulled")
	}
	if len(cfg.Webhooks) == 0 {
		appLogger.Warn("BROKER_WEBHOOK_SECRETS is empty: every broker webhook will be rejected")
	}

	return &Module{
		cfg:          cfg,
		log:          appLogger,
		pool:         pool,
		poolOwned:    poolOwned,
		pub:          pub,
		pubOwned:     pubOwned,
		jwtManager:   jwtManager,
		handler:      http.NewBrokerHandler(processor, puller, cfg.Tenants, appLogger),
		puller:       puller,
		outboxWorker: outboxWorker,
	}, nil
}

func (m *Module) Name() string { return "broker" }

// ServerConfig is how broker-svc serves HTTP when it runs alone.
func (m *Module) ServerConfig() app.Config {
	return app.Config{
		Addr:           ":" + m.cfg.Server.Port,
		ReadBufferSize: m.cfg.Server.ReadBufferSize,
		Logger:         m.log,
	}
}

func (m *Module) Mount(e *echo.Echo) {
	http.SetupRoutes(e, m.handler, m.log, m.jwtManager, m.cfg.Webhooks)
}

// Start pulls yesterday's statement of every source, once a day.
func (m *Module) Start(ctx context.Context) error {
	if m.outboxWorker != nil {
		m.outboxWorker.Start(ctx)
	}
	pullCtx, cancel := context.WithCancel(ctx)
	m.stopPull = cancel
	m.pullDone = make(chan struct{})
	go func() {
		defer close(m.pullDone)
		m.puller.Run(pullCtx, 15*time.Minute)
	}()
	return nil
}

func (m *Module) Stop(ctx context.Context) error {
	if m.outboxWorker != nil {
		m.outboxWorker.Stop()
	}
	var errs []error
	if m.stopPull != nil {
		m.stopPull()
		select {
		case <-m.pullDone:
		case <-ctx.Done():
			errs = append(errs, fmt.Errorf("statement pull did not stop: %w", ctx.Err()))
		}
	}
	if m.pubOwned && m.pub != nil {
		errs = append(errs, m.pub.Close())
	}
	if m.poolOwned && m.pool != nil {
		errs = append(errs, database.CloseDatabase(m.pool))
	}
	_ = m.log.Sync()
	return errors.Join(errs...)
}
