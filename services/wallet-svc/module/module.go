// Package module wires wallet-svc so it runs as its own binary or inside a combined one.
package module

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/app"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/featureflag"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/useraccess"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/config"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/http"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/worker"
)

// autoWithdrawInterval is how often users due for an automatic withdrawal are looked up.
const autoWithdrawInterval = time.Minute

// waitingTradesInterval is how often trades that waited for a place in the tree are looked up without a change of the tree.
const waitingTradesInterval = time.Minute

// settlementInterval is how often broker payments are read from the chain and settlement rules are applied.
const settlementInterval = 10 * time.Second

// Module is the wallet bounded context: ledger, affiliate tree, agreements and withdrawals.
type Module struct {
	cfg        *config.Config
	log        logger.Logger
	metrics    *telemetry.Metrics
	db         *pgxpool.Pool
	dbOwned    bool
	busOwned   bool
	jwtManager *security.JWTManager
	pub        messaging.Publisher
	sub        messaging.Subscriber

	// Nil in degraded mode (no database): no routes are served, so probes fail.
	handlers           *http.Handlers
	tenantUserRepo     repository.TenantUserRepository
	admin              http.AdminGuard
	outboxWorker       *database.OutboxWorker
	notifyWorker       *database.OutboxWorker
	noticeWorker       *database.OutboxWorker
	partnerWorker      *database.OutboxWorker
	brokerOutboxWorker *database.OutboxWorker
	tradeWorker        *worker.TradeIngestionWorker
	treeWorker         *worker.TreeSyncWorker
	withdrawalWorker   *worker.WithdrawalStatusWorker
	waitingWorker      *worker.PollWorker
	settlementWorker   *worker.PollWorker
	autoWithdrawWorker *worker.AutoWithdrawWorker
}

var _ app.Module = (*Module)(nil)

// Option configures the wallet module.
type Option func(*options)

type options struct {
	db      *pgxpool.Pool
	pub     messaging.Publisher
	sub     messaging.Subscriber
	metrics *telemetry.Metrics
	logger  logger.Logger

	payoutLimit           func() decimal.Decimal
	requiredConfirmations int64
	refundCheck           service.RefundCheckFunc
	paymentCheck          service.PaymentCheckFunc

	addressScreen service.AddressScreenFunc

	settlement settlementDeps
}

// settlementDeps is what settlements need from the other modules; both may be nil.
type settlementDeps struct {
	deposits   contracts.DepositSource
	statements service.StatementCheck
}

// WithDeposits injects payout-svc's reader of broker payments; without it only an admin can record them.
func WithDeposits(source contracts.DepositSource) Option {
	return func(o *options) {
		o.settlement.deposits = source
	}
}

// WithStatementCheck injects admin-svc's comparison of broker statements with the recorded trades; without it no release is checked.
func WithStatementCheck(check func(ctx context.Context, tenantID uuid.UUID, days []string) ([]string, error)) Option {
	return func(o *options) {
		o.settlement.statements = check
	}
}

// WithAddressScreen injects payout-svc's answer to whether an address is sanctioned; nil accepts every address.
func WithAddressScreen(screen func(ctx context.Context, address string) (sanctioned bool, err error)) Option {
	return func(o *options) {
		o.addressScreen = screen
	}
}

// WithPayoutLimit injects the largest withdrawal payout-svc accepts right now; it lowers the configured cap.
func WithPayoutLimit(current func() decimal.Decimal) Option {
	return func(o *options) {
		o.payoutLimit = current
	}
}

// WithRequiredConfirmations passes on the block depth payout-svc waits for, so clients can show it.
func WithRequiredConfirmations(blocks int64) Option {
	return func(o *options) {
		o.requiredConfirmations = blocks
	}
}

// WithRefundCheck injects payout-svc's answer to whether a withdrawal in review can still be paid on chain.
func WithRefundCheck(check func(ctx context.Context, withdrawalID uuid.UUID) (contracts.ChainCheck, error)) Option {
	return func(o *options) {
		o.refundCheck = check
	}
}

// WithPaymentCheck injects payout-svc's answer to whether a transaction paid a withdrawal.
func WithPaymentCheck(check func(ctx context.Context, withdrawalID uuid.UUID, txHash string) (contracts.ChainCheck, error)) Option {
	return func(o *options) {
		o.paymentCheck = check
	}
}

// WithDatabase allows sharing an existing database pool.
func WithDatabase(db *pgxpool.Pool) Option {
	return func(o *options) {
		o.db = db
	}
}

// WithBus allows injecting a shared publisher and subscriber.
func WithBus(pub messaging.Publisher, sub messaging.Subscriber) Option {
	return func(o *options) {
		o.pub = pub
		o.sub = sub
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

// New loads the wallet config from the environment and wires every dependency.
// A database outage starts the module in degraded mode instead of failing.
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

	jwtManager, err := security.NewJWTManager(security.JWTConfig{
		PublicKeyPEM: cfg.Auth.JwtPublicKeyPEM,
		KeyID:        cfg.Auth.JwtKeyId,
	})
	if err != nil {
		return nil, fmt.Errorf("init jwt verifier: %w", err)
	}

	var db *pgxpool.Pool
	var dbOwned bool
	if opt.db != nil {
		db = opt.db
	} else {
		var err error
		db, err = database.InitDatabase(context.Background(), database.DatabaseConfig{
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
			appLogger.Warn("database connection failed (service starting in degraded mode)", logger.Error(err))
			db = nil
		} else {
			appLogger.Info("database connected successfully")
			dbOwned = true
		}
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
		metrics = telemetry.NewMetrics("wallet_svc")
	}

	m := wire(db, appLogger, metrics, jwtManager, pub, sub, opt.settlement,
		[]service.PayoutWalletOption{service.WithPayoutWalletCooldown(cfg.PayoutWalletCooldown), service.WithAddressScreen(opt.addressScreen)},
		service.WithMaxWithdrawal(cfg.Withdrawal.Max()),
		service.WithApprovalThreshold(cfg.Withdrawal.Threshold()),
		service.WithOperatorApprovalMax(cfg.Withdrawal.OperatorMax()),
		service.WithPayoutLimit(opt.payoutLimit),
		service.WithRequiredConfirmations(opt.requiredConfirmations),
		service.WithRefundCheck(opt.refundCheck),
		service.WithPaymentCheck(opt.paymentCheck))
	m.cfg = cfg
	m.dbOwned = dbOwned
	m.busOwned = busOwned
	return m, nil
}

// wire builds repositories, services, handlers and workers; db may be nil (degraded mode).
func wire(
	db *pgxpool.Pool,
	appLogger logger.Logger,
	metrics *telemetry.Metrics,
	jwtManager *security.JWTManager,
	pub messaging.Publisher,
	sub messaging.Subscriber,
	settlement settlementDeps,
	payoutWalletOpts []service.PayoutWalletOption,
	walletOpts ...service.WalletOption,
) *Module {
	m := &Module{log: appLogger, metrics: metrics, db: db, jwtManager: jwtManager, pub: pub, sub: sub}
	if db == nil {
		return m
	}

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
	autoWithdrawRepo := repository.NewAutoWithdrawRepository(db)
	platformRepo := repository.NewPlatformRepository(db)
	outboxRepo := database.NewOutboxRepository(db)

	notifier := service.NewNotifier(outboxRepo)
	treeSyncSvc := service.NewTreeSyncService(txManager, tenantUserRepo, repository.NewBrokerTreeRepository(db), agreementRepo, notifier)
	affiliateSvc := service.NewAffiliateService(txManager, tenantUserRepo, agreementRepo, txRepo, commRepo, walletRepo, repository.NewTradingAccountRepository(db), platformRepo, treeSyncSvc,
		service.WithAffiliateMetrics(metrics), service.WithAffiliateNotifier(notifier))
	flags := func(ctx context.Context, key string, tenantID uuid.UUID) (bool, error) {
		return featureflag.Enabled(ctx, db, key, tenantID)
	}
	audit := func(ctx context.Context, e adminaccess.Entry) error { return adminaccess.Record(ctx, db, e) }
	walletOpts = append(walletOpts, service.WithWalletMetrics(metrics), service.WithFlags(flags), service.WithAudit(audit))
	walletSvc := service.NewWalletService(txManager, walletRepo, withdrawalRepo, userWalletRepo, tenantUserRepo, userRepo, pub, outboxRepo, walletOpts...)
	settlementSvc := service.NewSettlementAutomation(
		service.NewSettlementService(txManager, repository.NewSettlementRepository(db), notifier, audit, settlement.statements), settlement.deposits)
	ingestFailureSvc := service.NewIngestFailureService(txManager, repository.NewIngestFailureRepository(db), affiliateSvc, audit)
	treeSvc := service.NewTreeService(txManager, tenantUserRepo, agreementRepo, notifier)
	agreementSvc := service.NewAgreementService(txManager, tenantUserRepo, agreementRepo, notifier)
	payoutWalletSvc := service.NewPayoutWalletService(txManager, userWalletRepo, walletOtpRepo, tenantUserRepo, userRepo, pub, outboxRepo, payoutWalletOpts...)
	tradeQuerySvc := service.NewTradeQueryService(txRepo, commRepo, tenantUserRepo, walletRepo)
	autoWithdrawSvc := service.NewAutoWithdrawService(autoWithdrawRepo, userWalletRepo, func() decimal.Decimal { return walletSvc.WithdrawalLimits().MaxAmount }, flags)

	m.handlers = &http.Handlers{
		TradeHandler:        http.NewTradeHandler(appLogger, affiliateSvc).WithRecalls(ingestFailureSvc),
		TradeQueryHandler:   http.NewTradeQueryHandler(appLogger, tradeQuerySvc),
		TreeHandler:         http.NewTreeHandler(appLogger, treeSvc),
		AgreementHandler:    http.NewAgreementHandler(appLogger, agreementSvc),
		WalletHandler:       http.NewWalletHandler(appLogger, walletSvc, payoutWalletSvc),
		WithdrawalHandler:   http.NewWithdrawalHandler(appLogger, walletSvc),
		AutoWithdrawHandler: http.NewAutoWithdrawHandler(appLogger, autoWithdrawSvc),

		SettlementHandler:    http.NewSettlementHandler(settlementSvc),
		PlatformHandler:      http.NewPlatformHandler(service.NewPlatformService(txManager, platformRepo, tenantUserRepo, audit)),
		IngestFailureHandler: http.NewIngestFailureHandler(appLogger, ingestFailureSvc),
	}
	m.tenantUserRepo = tenantUserRepo
	m.admin = http.AdminGuard{Access: useraccess.Callers(db), Tx: txManager, Audit: audit}

	m.outboxWorker = database.NewOutboxWorker(contracts.ServiceWallet, outboxRepo, pub, metrics, appLogger, 1*time.Second)
	m.notifyWorker = database.NewOutboxWorker(service.NotificationOutboxService, outboxRepo, pub, metrics, appLogger, 1*time.Second)
	m.noticeWorker = database.NewOutboxWorker(service.NoticeOutboxService, outboxRepo, pub, metrics, appLogger, 1*time.Second)
	m.partnerWorker = database.NewOutboxWorker(service.PartnerOutboxService, outboxRepo, pub, metrics, appLogger, 1*time.Second)
	// Dispatch rebate events persisted by standalone broker-svc onto this process's bus.
	m.brokerOutboxWorker = database.NewOutboxWorker(contracts.ServiceBroker, outboxRepo, pub, metrics, appLogger, 1*time.Second)
	m.tradeWorker = worker.NewTradeIngestionWorker(sub, affiliateSvc, ingestFailureSvc, appLogger)
	m.waitingWorker = worker.NewPollWorker(service.NewWaitingTradeService(treeSyncSvc, txRepo, affiliateSvc, ingestFailureSvc), waitingTradesInterval,
		"waiting trades not split, will retry", appLogger)
	m.settlementWorker = worker.NewPollWorker(settlementSvc, settlementInterval, "automatic settlement failed, will retry", appLogger)
	m.treeWorker = worker.NewTreeSyncWorker(sub, treeSyncSvc, m.waitingWorker.Wake, appLogger)
	m.withdrawalWorker = worker.NewWithdrawalStatusWorker(sub, walletSvc, appLogger)
	m.autoWithdrawWorker = worker.NewAutoWithdrawWorker(
		service.NewAutoWithdrawRunner(txManager, autoWithdrawRepo, userWalletRepo, walletRepo, withdrawalRepo, walletSvc, flags, appLogger),
		autoWithdrawInterval, appLogger)
	return m
}

// WithdrawalGuards are the configured limits on payouts; the vault may lower MaxAmount further.
type WithdrawalGuards struct {
	MaxAmount, ApprovalThreshold, OperatorApprovalMax decimal.Decimal
	WalletCooldown                                    time.Duration
}

func (m *Module) WithdrawalGuards() WithdrawalGuards {
	w := m.cfg.Withdrawal
	return WithdrawalGuards{MaxAmount: w.Max(), ApprovalThreshold: w.Threshold(), OperatorApprovalMax: w.OperatorMax(),
		WalletCooldown: m.cfg.PayoutWalletCooldown}
}

func (m *Module) Name() string { return "wallet" }

// ServerConfig is how wallet-svc serves HTTP when it runs alone.
func (m *Module) ServerConfig() app.Config {
	return app.Config{
		Addr:           ":" + m.cfg.Server.Port,
		ReadBufferSize: m.cfg.Server.ReadBufferSize,
		Logger:         m.log,
		RequestMetrics: m.metrics.Middleware(),
	}
}

func (m *Module) Mount(e *echo.Echo) {
	if m.handlers == nil {
		return
	}
	http.SetupRoutes(e, *m.handlers, m.metrics, m.jwtManager, m.tenantUserRepo, m.admin)
}

func (m *Module) Start(ctx context.Context) error {
	if m.handlers == nil {
		return nil
	}
	m.outboxWorker.Start(ctx)
	m.notifyWorker.Start(ctx)
	m.noticeWorker.Start(ctx)
	m.partnerWorker.Start(ctx)
	if err := m.tradeWorker.Start(ctx); err != nil {
		return fmt.Errorf("start trade worker: %w", err)
	}
	if err := m.treeWorker.Start(ctx); err != nil {
		return fmt.Errorf("start tree worker: %w", err)
	}
	if err := m.withdrawalWorker.Start(ctx); err != nil {
		return fmt.Errorf("start withdrawal worker: %w", err)
	}
	// Start after tradeWorker and treeWorker subscribe so synchronous MemoryBus dispatch never misses the first batch.
	m.brokerOutboxWorker.Start(ctx)
	m.waitingWorker.Start(ctx)
	m.settlementWorker.Start(ctx)
	m.autoWithdrawWorker.Start(ctx)
	return nil
}

// Stop drains the outbox before closing the bus it publishes to.
func (m *Module) Stop(context.Context) error {
	if m.settlementWorker != nil {
		m.settlementWorker.Stop()
	}
	if m.waitingWorker != nil {
		m.waitingWorker.Stop()
	}
	if m.autoWithdrawWorker != nil {
		m.autoWithdrawWorker.Stop()
	}
	if m.brokerOutboxWorker != nil {
		m.brokerOutboxWorker.Stop()
	}
	if m.outboxWorker != nil {
		m.outboxWorker.Stop()
	}
	if m.notifyWorker != nil {
		m.notifyWorker.Stop()
	}
	if m.noticeWorker != nil {
		m.noticeWorker.Stop()
	}
	if m.partnerWorker != nil {
		m.partnerWorker.Stop()
	}
	if m.withdrawalWorker != nil {
		m.withdrawalWorker.Stop()
	}
	if m.tradeWorker != nil {
		m.tradeWorker.Stop()
	}
	if m.treeWorker != nil {
		m.treeWorker.Stop()
	}
	var errs []error
	if m.busOwned {
		if m.pub != nil {
			errs = append(errs, m.pub.Close())
		}
		if m.sub != nil && any(m.sub) != any(m.pub) {
			errs = append(errs, m.sub.Close())
		}
	}
	if m.dbOwned && m.db != nil {
		errs = append(errs, database.CloseDatabase(m.db))
	}
	return errors.Join(errs...)
}
