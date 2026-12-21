// Package module wires admin-svc: read-only admin views over the broker data the other modules store.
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

// Module serves /api/v1/admin/*; it has no workers and never writes.
type Module struct {
	handler    *http.Handler
	jwtManager *security.JWTManager
}

var _ app.Module = (*Module)(nil)

type Option func(*options)

type options struct {
	db     database.DBTX
	logger logger.Logger
}

// WithDatabase injects the shared pool; the module only runs SELECTs on it.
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
	jwtManager, err := security.NewVerifierFromEnv()
	if err != nil {
		return nil, fmt.Errorf("init jwt verifier: %w", err)
	}
	return &Module{handler: http.NewHandler(repository.New(o.db), o.logger), jwtManager: jwtManager}, nil
}

func (m *Module) Name() string { return "admin" }

func (m *Module) Mount(e *echo.Echo) { http.SetupRoutes(e, m.handler, m.jwtManager) }

func (m *Module) Start(context.Context) error { return nil }

func (m *Module) Stop(context.Context) error { return nil }
