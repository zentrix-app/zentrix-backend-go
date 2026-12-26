// Package module wires compliance-svc: identity checks (KYC) and support tickets.
package module

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/app"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/config"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/compliance-svc/internal/http"
	"github.com/zentrix-app/zentrix-backend-go/services/compliance-svc/internal/repository"
)

// Module serves /api/v1/kyc, /api/v1/support/* and their admin sides; its one worker publishes member notices.
type Module struct {
	db         *pgxpool.Pool
	handler    *http.Handler
	jwtManager *security.JWTManager
	notices    *database.OutboxWorker
}

var _ app.Module = (*Module)(nil)

type Option func(*options)

type options struct {
	db      *pgxpool.Pool
	pub     messaging.Publisher
	metrics *telemetry.Metrics
	logger  logger.Logger
}

func WithDatabase(db *pgxpool.Pool) Option { return func(o *options) { o.db = db } }

// WithPublisher injects the bus that notification-svc listens on.
func WithPublisher(pub messaging.Publisher) Option { return func(o *options) { o.pub = pub } }

func WithMetrics(m *telemetry.Metrics) Option { return func(o *options) { o.metrics = m } }

func WithLogger(log logger.Logger) Option { return func(o *options) { o.logger = log } }

func New(opts ...Option) (*Module, error) {
	var o options
	for _, fn := range opts {
		fn(&o)
	}
	if o.db == nil || o.pub == nil || o.logger == nil {
		return nil, errors.New("compliance module needs a database, a publisher and a logger")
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
		o.logger.Warn("compliance: DATA_ENCRYPTION_KEY not set, identity checks cannot be submitted")
	}
	outbox := database.NewOutboxRepository(o.db)
	return &Module{
		db:         o.db,
		handler:    http.NewHandler(repository.New(o.db, outbox, cipher), o.logger),
		jwtManager: jwtManager,
		notices:    database.NewOutboxWorker(repository.NotificationOutboxService, outbox, o.pub, o.metrics, o.logger, time.Second),
	}, nil
}

func (m *Module) Name() string { return "compliance" }

func (m *Module) Mount(e *echo.Echo) { http.SetupRoutes(e, m.handler, m.jwtManager, m.db) }

func (m *Module) Start(ctx context.Context) error {
	m.notices.Start(ctx)
	return nil
}

func (m *Module) Stop(context.Context) error {
	m.notices.Stop()
	return nil
}
