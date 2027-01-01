// Package module wires notification-svc so it runs as its own binary or inside a combined one.
package module

import (
	"context"
	"errors"
	"fmt"
	nethttp "net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/redis/go-redis/v9"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/app"
	coreConfig "github.com/zentrix-app/zentrix-backend-go/pkg/core/config"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/useraccess"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/config"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/http"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/idempotency"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/sender"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/service"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/worker"
)

const minServiceToken = 32

// Module is the notification bounded context: OTP emails, payout receipts and admin alerts.
type Module struct {
	cfg         *config.Config
	log         logger.Logger
	jwtManager  *security.JWTManager
	access      echo.MiddlewareFunc
	notifSvc    service.NotificationService
	emails      *service.EmailCenter
	sub         messaging.Subscriber
	subOwned    bool
	dedup       idempotency.Deduplicator
	notifWorker *worker.NotificationWorker
	stopConsume context.CancelFunc
}

var _ app.Module = (*Module)(nil)

// Option configures the notification module.
type Option func(*options)

type options struct {
	sub     messaging.Subscriber
	db      database.DBTX
	logger  logger.Logger
	metrics *telemetry.Metrics
}

// WithSubscriber allows injecting a shared subscriber.
func WithSubscriber(sub messaging.Subscriber) Option {
	return func(o *options) {
		o.sub = sub
	}
}

// WithDatabase allows injecting database connection pool for notification persistence.
func WithDatabase(db database.DBTX) Option {
	return func(o *options) {
		o.db = db
	}
}

// WithMetrics shares the metrics registry of the server; without it nothing is counted.
func WithMetrics(m *telemetry.Metrics) Option {
	return func(o *options) { o.metrics = m }
}

// WithLogger allows sharing an existing logger (e.g. in monoservice mode).
func WithLogger(log logger.Logger) Option {
	return func(o *options) {
		o.logger = log
	}
}

// New loads the notification config from the environment and wires every dependency.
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
	appLogger.Info("starting notification service",
		logger.String("port", cfg.Server.Port),
		logger.String("email_provider", cfg.Email.Provider),
		logger.String("env", cfg.Environment),
	)

	if t := cfg.Email.ServiceToken; t != "" && len(t) < minServiceToken {
		return nil, fmt.Errorf("EMAIL_SERVICE_TOKEN needs at least %d characters", minServiceToken)
	}

	jwtManager, err := security.NewVerifierFromEnv()
	if err != nil {
		return nil, fmt.Errorf("init jwt verifier: %w", err)
	}

	// Email Sender (SMTP or Mock)
	smtpReady := cfg.Email.Provider == "smtp" && cfg.Email.SMTP.Host != "" && cfg.Email.SMTP.User != ""
	telegramReady := cfg.Telegram.BotToken != "" && cfg.Telegram.AdminChatID != ""
	webhookURL := cfg.AlertWebhook.EffectiveWebhookURL()
	webhookReady := webhookURL != ""
	fallbackEmailReady := strings.TrimSpace(cfg.AlertWebhook.FallbackEmail) != "" && smtpReady
	preprodMock := coreConfig.GetBool("ALLOW_PREPROD_MOCK", false)
	if strings.EqualFold(cfg.Environment, "production") && !preprodMock {
		if !smtpReady {
			return nil, errors.New("production requires EMAIL_PROVIDER=smtp with SMTP_HOST and SMTP_USER set")
		}
		if !telegramReady && !webhookReady && !fallbackEmailReady {
			return nil, errors.New("production requires at least one admin alert channel (ALERT_DISCORD_WEBHOOK_URL, ALERT_WEBHOOK_URL, ALERT_FALLBACK_EMAIL, or TELEGRAM_BOT_TOKEN + TELEGRAM_ADMIN_CHAT_ID)")
		}
	} else if strings.EqualFold(cfg.Environment, "production") && preprodMock {
		appLogger.Warn("ALLOW_PREPROD_MOCK=true: allowing non-SMTP email / optional admin alerts in production")
	}
	var emailSender sender.EmailSender
	if smtpReady {
		emailSender = sender.NewSMTPEmailSender(
			cfg.Email.SMTP.Host,
			cfg.Email.SMTP.Port,
			cfg.Email.SMTP.User,
			cfg.Email.SMTP.Password,
			cfg.Email.From.Email,
			cfg.Email.From.Name,
			appLogger,
		)
		appLogger.Info("using SMTP email sender",
			logger.String("host", cfg.Email.SMTP.Host),
			logger.String("port", cfg.Email.SMTP.Port),
			logger.String("from", cfg.Email.From.Email),
		)
	} else {
		emailSender = sender.NewMockEmailSender(appLogger)
		appLogger.Info("using Mock in-memory email sender (local/test mode)")
	}

	// Telegram Sender (HTTP Bot API client, or nil/Mock when unconfigured)
	var telegramSender sender.TelegramSender
	if cfg.Telegram.BotToken != "" {
		telegramSender = sender.NewHTTPTelegramSender(cfg.Telegram.BotToken, appLogger)
		appLogger.Info("using HTTP Telegram sender",
			logger.String("admin_chat_id", cfg.Telegram.AdminChatID),
		)
	} else if !webhookReady && cfg.AlertWebhook.FallbackEmail == "" {
		telegramSender = sender.NewMockTelegramSender(appLogger)
		appLogger.Info("using Mock in-memory Telegram sender (no bot token configured)")
	} else {
		appLogger.Info("Telegram sender disabled; using configured webhook/email alert fallback")
	}

	// Webhook Sender (Discord / Slack / Lark / ntfy)
	var webhookSender sender.WebhookSender
	if webhookReady {
		webhookSender = sender.NewHTTPWebhookSender(
			webhookURL,
			appLogger,
			sender.WithWebhookDialect(sender.WebhookDialect(cfg.AlertWebhook.WebhookFormat)),
		)
		appLogger.Info("using HTTP Webhook sender for admin alerts",
			logger.String("format", cfg.AlertWebhook.WebhookFormat),
		)
	}

	// Redis Client & Idempotency Deduplicator
	var redisClient *redis.Client
	if cfg.Redis.Enabled {
		redisAddr := cfg.Redis.Addr()
		redisClient = redis.NewClient(&redis.Options{
			Addr:     redisAddr,
			Password: cfg.Redis.Password,
			DB:       cfg.Redis.DB,
		})

		// Probe Redis connectivity with 2s timeout
		pingCtx, pingCancel := context.WithTimeout(context.Background(), 2*time.Second)
		if err := redisClient.Ping(pingCtx).Err(); err != nil {
			appLogger.Warn("Redis ping check failed; deduplicator will fall back to in-memory",
				logger.String("redis_addr", redisAddr),
				logger.Error(err),
			)
		} else {
			appLogger.Info("connected to Redis for event deduplication",
				logger.String("redis_addr", redisAddr),
				logger.Int("db", cfg.Redis.DB),
			)
		}
		pingCancel()
	} else {
		appLogger.Info("Redis not enabled; using in-memory deduplicator")
	}

	// Fails open: if Redis errors, dedup falls back to per-process memory, so replicas may double-send.
	dedup := idempotency.NewDeduplicator(redisClient, cfg.Idempotency.TTL, cfg.Idempotency.Prefix, appLogger)

	// Core Notification Service
	notifSvc := service.NewNotificationService(
		emailSender,
		telegramSender,
		dedup,
		cfg.Telegram.AdminChatID,
		appLogger,
	)
	notifSvc.SetAdminAlertConfig(webhookSender, cfg.AlertWebhook.FallbackEmail)
	access := denyCallers
	var emails *service.EmailCenter
	if opt.db != nil {
		access = useraccess.Callers(opt.db)
		repo := repository.NewNotificationRepository(opt.db)
		notifSvc.SetRepository(repo)
		if db, ok := opt.db.(repository.EmailDB); ok {
			from := sender.Address{Name: cfg.Email.From.Name, Email: cfg.Email.From.Email}
			emails = service.NewEmailCenter(repository.NewEmailRepository(db), emailSender, from, appLogger).WithMetrics(opt.metrics)
			notifSvc.SetEmailCenter(emails)
		}
		appLogger.Info("wired notification repository with database")
	}

	var sub messaging.Subscriber
	var subOwned bool
	if opt.sub != nil {
		sub = opt.sub
	} else {
		sub = messaging.NewMemoryBus(appLogger)
		subOwned = true
		appLogger.Info("using in-memory message bus")
	}

	return &Module{
		cfg:         cfg,
		log:         appLogger,
		jwtManager:  jwtManager,
		access:      access,
		notifSvc:    notifSvc,
		emails:      emails,
		sub:         sub,
		subOwned:    subOwned,
		dedup:       dedup,
		notifWorker: worker.NewNotificationWorker(sub, notifSvc, cfg.Events.Topic, cfg.Events.GroupID, appLogger),
	}, nil
}

// denyCallers is used without a database, where neither an admin's scope nor a member's status can be checked.
func denyCallers(echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		return response.Error(c, nethttp.StatusServiceUnavailable, "notifications need a database", nil)
	}
}

// EmailSender is "smtp" when emails really leave the server, "mock" when they are only logged.
func (m *Module) EmailSender() string { return m.cfg.Email.Provider }

func (m *Module) Name() string { return "notification" }

// ServerConfig is how notification-svc serves HTTP when it runs alone.
func (m *Module) ServerConfig() app.Config {
	return app.Config{
		Addr:            ":" + m.cfg.Server.Port,
		ReadBufferSize:  m.cfg.Server.ReadBufferSize,
		ShutdownTimeout: 10 * time.Second,
		Logger:          m.log,
	}
}

func (m *Module) Mount(e *echo.Echo) {
	http.SetupRoutes(e, m.notifSvc, m.cfg.Email.Provider, m.log, m.jwtManager, m.access)
	if m.emails != nil {
		http.SetupEmailRoutes(e, m.emails, m.cfg.Email.Provider, m.cfg.Email.ServiceToken, m.log, m.jwtManager, m.access)
	}
}

func (m *Module) Start(ctx context.Context) error {
	consumeCtx, cancel := context.WithCancel(ctx)
	m.stopConsume = cancel
	if m.emails != nil {
		go m.emails.PruneLoop(consumeCtx)
	}
	if err := m.notifWorker.Start(consumeCtx); err != nil {
		m.log.Warn("failed to start notification worker", logger.Error(err))
	} else {
		m.log.Info("notification worker subscribed to message bus",
			logger.String("topic", m.cfg.Events.Topic),
			logger.String("group", m.cfg.Events.GroupID),
		)
	}
	return nil
}

// Stop ends consuming; an in-flight message is not committed and is redelivered on restart.
func (m *Module) Stop(context.Context) error {
	if m.stopConsume != nil {
		m.stopConsume()
	}
	var errs []error
	if m.subOwned && m.sub != nil {
		errs = append(errs, m.sub.Close())
	}
	if m.dedup != nil {
		errs = append(errs, m.dedup.Close())
	}
	_ = m.log.Sync()
	return errors.Join(errs...)
}
