// Package module wires admin-svc: admin views over broker data, plus plans, subscriptions, invoices, audit log and feature flags.
package module

import (
	"context"
	"errors"
	"fmt"

	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/app"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/admin-svc/internal/http"
	"github.com/zentrix-app/zentrix-backend-go/services/admin-svc/internal/repository"
)

// Module serves /api/v1/admin/*; it has no workers. It writes only billing and flag tables plus the audit log.
type Module struct {
	handler    *http.Handler
	jwtManager *security.JWTManager
	db         database.DBTX
}

var _ app.Module = (*Module)(nil)

type Option func(*options)

type options struct {
	db     database.DBTX
	logger logger.Logger
}

// WithDatabase injects the shared pool; it must be able to open transactions, as *pgxpool.Pool can.
func WithDatabase(db database.DBTX) Option {
	return func(o *options) { o.db = db }
}

func WithLogger(log logger.Logger) Option {
	return func(o *options) { o.logger = log }
}

func New(opts ...Option) (*Module, error) {
	var o options
	for _, fn := range opts {
		fn(&o)
	}
	if o.db == nil {
		return nil, errors.New("admin module needs a database")
	}
	if o.logger == nil {
		return nil, errors.New("admin module needs a logger")
	}
	db, ok := o.db.(repository.DB)
	if !ok {
		return nil, errors.New("admin module needs a database that can open transactions")
	}
	jwtManager, err := security.NewVerifierFromEnv()
	if err != nil {
		return nil, fmt.Errorf("init jwt verifier: %w", err)
	}
	return &Module{handler: http.NewHandler(repository.New(db), o.logger), jwtManager: jwtManager, db: db}, nil
}

func (m *Module) Name() string { return "admin" }

func (m *Module) Mount(e *echo.Echo) { http.SetupRoutes(e, m.handler, m.jwtManager, m.db) }

func (m *Module) Start(context.Context) error { return nil }

func (m *Module) Stop(context.Context) error { return nil }
