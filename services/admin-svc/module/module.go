// Package module wires admin-svc: admin views over broker data, plus plans, subscriptions, invoices, audit log and feature flags.
package module

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/app"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/admin-svc/internal/http"
	"github.com/zentrix-app/zentrix-backend-go/services/admin-svc/internal/repository"
)

// Module serves /api/v1/admin/*; it has no workers. It writes only billing and flag tables, the audit log and the notification outbox.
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
	vault  http.VaultBalance
	system http.SystemSource

	treasury *contracts.DepositAccount
}

// SystemInfo and WithdrawalPolicy are what cmd/server tells the system page.
type (
	SystemInfo       = http.SystemInfo
	WithdrawalPolicy = http.WithdrawalPolicy
)

// WithDatabase injects the shared pool; it must be able to open transactions, as *pgxpool.Pool can.
func WithDatabase(db database.DBTX) Option {
	return func(o *options) { o.db = db }
}

func WithLogger(log logger.Logger) Option {
	return func(o *options) { o.logger = log }
}

// WithVaultBalance supplies the USDT the payout vault can pay now; without it solvency reports no vault figure.
func WithVaultBalance(fn func(ctx context.Context) (decimal.Decimal, error)) Option {
	return func(o *options) { o.vault = fn }
}

// WithSystem supplies the system page; prometheusURL is empty when this environment has no Prometheus.
func WithSystem(info func() SystemInfo, prometheusURL string) Option {
	return func(o *options) { o.system = http.SystemSource{Info: info, PrometheusURL: prometheusURL} }
}

// WithDeposits names the treasury brokers pay to; a nil source means the server reads none.
func WithDeposits(source contracts.DepositSource) Option {
	return func(o *options) {
		if source != nil {
			account := source.Account()
			o.treasury = &account
		}
	}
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
	return &Module{handler: http.NewHandler(repository.New(db), o.logger, o.vault, o.treasury, o.system), jwtManager: jwtManager, db: db}, nil
}

// NoticeCount is how many live warnings of one kind a tenant has; TenantCode is "" for the platform itself.
type NoticeCount struct {
	Kind, Level, TenantCode string
	Count                   int
}

// NoticeCounts summarises every live warning of the platform for monitoring.
func (m *Module) NoticeCounts(ctx context.Context) ([]NoticeCount, error) {
	list, err := m.handler.PlatformNotices(ctx)
	if err != nil {
		return nil, err
	}
	index := map[NoticeCount]int{}
	for _, n := range list {
		k := NoticeCount{Kind: n.Kind, Level: n.Level}
		if n.TenantCode != nil {
			k.TenantCode = *n.TenantCode
		}
		index[k]++
	}
	out := make([]NoticeCount, 0, len(index))
	for k, count := range index {
		k.Count = count
		out = append(out, k)
	}
	return out, nil
}

// StatementMismatches returns those of days (YYYY-MM-DD, UTC) whose broker statement differs from the recorded trades, oldest first.
func (m *Module) StatementMismatches(ctx context.Context, tenantID uuid.UUID, days []string) ([]string, error) {
	return m.handler.StatementMismatches(ctx, tenantID, days)
}

func (m *Module) Name() string { return "admin" }

func (m *Module) Mount(e *echo.Echo) { http.SetupRoutes(e, m.handler, m.jwtManager, m.db) }

func (m *Module) Start(context.Context) error { return nil }

func (m *Module) Stop(context.Context) error { return nil }
