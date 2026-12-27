// Package module wires partner-svc: API keys and webhooks for brokers' own systems.
package module

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/app"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/config"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/partner-svc/internal/http"
	"github.com/zentrix-app/zentrix-backend-go/services/partner-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/partner-svc/internal/webhook"
)

const consumerGroup = "partner-svc"

// Module serves /api/v1/admin/partner/* and /api/v1/partner/*, and sends webhooks. It never writes money tables.
type Module struct {
	db         *pgxpool.Pool
	handler    *http.Handler
	hooks      *webhook.Dispatcher
	sub        messaging.Subscriber
	jwtManager *security.JWTManager
}

var _ app.Module = (*Module)(nil)

type Option func(*options)

type options struct {
	db      *pgxpool.Pool
	sub     messaging.Subscriber
	logger  logger.Logger
	metrics *telemetry.Metrics
}

func WithDatabase(db *pgxpool.Pool) Option { return func(o *options) { o.db = db } }

// WithSubscriber injects the bus that carries contracts.TopicPartnerEvents.
func WithSubscriber(sub messaging.Subscriber) Option { return func(o *options) { o.sub = sub } }

func WithLogger(log logger.Logger) Option { return func(o *options) { o.logger = log } }

// WithMetrics shares the metrics registry of the server; without it nothing is counted.
func WithMetrics(m *telemetry.Metrics) Option { return func(o *options) { o.metrics = m } }

func New(opts ...Option) (*Module, error) {
	var o options
	for _, fn := range opts {
		fn(&o)
	}
	if o.db == nil || o.sub == nil || o.logger == nil {
		return nil, errors.New("partner module needs a database, a subscriber and a logger")
	}
	jwtManager, err := security.NewVerifierFromEnv()
	if err != nil {
		return nil, fmt.Errorf("init jwt verifier: %w", err)
	}
	var cipher *security.Cipher
	if key := config.Get("DATA_ENCRYPTION_KEY", ""); key != "" {
		if cipher, err = security.NewCipherFromBase64(key); err != nil {
			return nil, fmt.Errorf("DATA_ENCRYPTION_KEY: %w", err)
		}
	} else {
		o.logger.Warn("partner: DATA_ENCRYPTION_KEY not set, webhooks cannot be created")
	}
	env := config.Get("APP_ENV", "production")
	allowPrivate := strings.EqualFold(env, "local") || strings.EqualFold(env, "development")
	repo := repository.New(o.db, cipher)
	hooks := webhook.NewDispatcher(repo, allowPrivate, o.logger).WithMetrics(o.metrics)
	return &Module{db: o.db, handler: http.NewHandler(repo, hooks, allowPrivate, o.logger), hooks: hooks, sub: o.sub, jwtManager: jwtManager}, nil
}

func (m *Module) Name() string { return "partner" }

func (m *Module) Mount(e *echo.Echo) { http.SetupRoutes(e, m.handler, m.jwtManager, m.db) }

func (m *Module) Start(ctx context.Context) error {
	if err := m.sub.Subscribe(ctx, contracts.TopicPartnerEvents, consumerGroup, m.hooks.HandleEvent); err != nil {
		return fmt.Errorf("subscribe to partner events: %w", err)
	}
	m.hooks.Start(ctx)
	return nil
}

func (m *Module) Stop(ctx context.Context) error { return m.hooks.Stop(ctx) }
