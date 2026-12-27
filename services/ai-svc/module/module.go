// Package module wires ai-svc: the cashflow briefing and chat over the numbers the wallet module stores.
package module

import (
	"context"
	"errors"
	"fmt"

	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/app"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/config"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/ai-svc/internal/http"
	"github.com/zentrix-app/zentrix-backend-go/services/ai-svc/internal/narrator"
)

// Module serves /api/v1/ai/*; it has no workers and never writes.
type Module struct {
	handler    *http.Handler
	jwtManager *security.JWTManager
}

var _ app.Module = (*Module)(nil)

type Option func(*options)

type options struct {
	db      database.DBTX
	logger  logger.Logger
	metrics *telemetry.Metrics
}

// WithDatabase injects the shared pool; the module only runs SELECTs on it.
func WithDatabase(db database.DBTX) Option {
	return func(o *options) { o.db = db }
}

func WithLogger(log logger.Logger) Option {
	return func(o *options) { o.logger = log }
}

// WithMetrics shares the metrics registry of the server; without it nothing is counted.
func WithMetrics(m *telemetry.Metrics) Option {
	return func(o *options) { o.metrics = m }
}

func New(opts ...Option) (*Module, error) {
	var o options
	for _, fn := range opts {
		fn(&o)
	}
	if o.db == nil {
		return nil, errors.New("ai module needs a database")
	}
	if o.logger == nil {
		return nil, errors.New("ai module needs a logger")
	}
	jwtManager, err := security.NewVerifierFromEnv()
	if err != nil {
		return nil, fmt.Errorf("init jwt verifier: %w", err)
	}
	var n http.Narrator
	if key := config.Get("ANTHROPIC_API_KEY", ""); key != "" {
		model := config.Get("AI_CASHFLOW_MODEL", narrator.DefaultModel)
		n = narrator.New(key, model, "", config.GetDuration("AI_CASHFLOW_TIMEOUT", narrator.DefaultTimeout)).WithMetrics(o.metrics)
		o.logger.Info("ai: answers are phrased by Claude", logger.String("model", model))
	} else {
		o.logger.Info("ai: ANTHROPIC_API_KEY is empty, answers are rule-based")
	}
	h := http.NewHandler(o.db, n, o.logger,
		config.GetInt("AI_CASHFLOW_REQUESTS_PER_MINUTE", http.DefaultRequestsPerMinute),
		config.GetInt("AI_CASHFLOW_MODEL_CALLS_PER_HOUR", http.DefaultModelCallsPerHour))
	return &Module{handler: h, jwtManager: jwtManager}, nil
}

func (m *Module) Name() string { return "ai" }

func (m *Module) Mount(e *echo.Echo) { http.SetupRoutes(e, m.handler, m.jwtManager) }

func (m *Module) Start(context.Context) error { return nil }

func (m *Module) Stop(context.Context) error { return nil }
