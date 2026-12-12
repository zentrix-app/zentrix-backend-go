// Package app runs one or more service modules behind a single HTTP server, so the same
// module code ships as its own microservice or inside a combined binary.
package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/config"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
)

// Module is one bounded context. Other modules reach it only through events and HTTP, never its internals.
type Module interface {
	Name() string
	// Mount registers the module's HTTP routes.
	Mount(e *echo.Echo)
	// Start launches background workers; ctx is cancelled only after Stop, as a backstop.
	Start(ctx context.Context) error
	// Stop drains the module's workers and releases its resources after HTTP has drained.
	Stop(ctx context.Context) error
}

// Config describes the HTTP server shared by the modules.
type Config struct {
	Addr            string
	ReadBufferSize  int
	ShutdownTimeout time.Duration
	// HTTP server timeouts protect against slowloris and hung connections.
	// Zero values use safe production defaults.
	ReadHeaderTimeout time.Duration
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration
	// IPExtractor controls how Echo derives c.RealIP(); defaults to trusting
	// loopback and private proxies (Nginx ingress / Docker network).
	IPExtractor echo.IPExtractor
	Logger      logger.Logger
	// RequestMetrics, when set, records every request; it runs outside Recover so panics count as 500.
	RequestMetrics echo.MiddlewareFunc
	// AllowedOrigins defines the exact origins permitted to make cross-origin requests.
	// If nil, it falls back to parsing CORS_ALLOWED_ORIGINS from the environment.
	AllowedOrigins []string
}

const (
	defaultShutdownTimeout   = 5 * time.Second
	defaultReadHeaderTimeout = 5 * time.Second
	defaultReadTimeout       = 15 * time.Second
	defaultWriteTimeout      = 30 * time.Second
	defaultIdleTimeout       = 60 * time.Second
)

// NewServer returns an Echo server with the shared middleware chain.
func NewServer(cfg Config) *echo.Echo {
	if cfg.Logger == nil {
		cfg.Logger = logger.NewZapLogger(nil)
	}
	e := echo.New()
	e.HideBanner = true
	e.HidePort = true
	e.HTTPErrorHandler = response.CustomHTTPErrorHandler
	if cfg.ReadBufferSize > 0 {
		e.Server.MaxHeaderBytes = cfg.ReadBufferSize
	}
	e.Server.ReadHeaderTimeout = positiveDurationOr(cfg.ReadHeaderTimeout, defaultReadHeaderTimeout)
	e.Server.ReadTimeout = positiveDurationOr(cfg.ReadTimeout, defaultReadTimeout)
	e.Server.WriteTimeout = positiveDurationOr(cfg.WriteTimeout, defaultWriteTimeout)
	e.Server.IdleTimeout = positiveDurationOr(cfg.IdleTimeout, defaultIdleTimeout)

	if cfg.IPExtractor != nil {
		e.IPExtractor = cfg.IPExtractor
	} else {
		e.IPExtractor = echo.ExtractIPFromXFFHeader(
			echo.TrustLoopback(true),
			echo.TrustPrivateNet(true),
		)
	}

	allowedOrigins := cfg.AllowedOrigins
	if allowedOrigins == nil {
		allowedOrigins = config.GetArray("CORS_ALLOWED_ORIGINS", nil)
	}
	if len(allowedOrigins) == 0 {
		cfg.Logger.Warn("CORS allowed origins is empty, all cross-origin browser requests will be rejected")
	}

	chain := []echo.MiddlewareFunc{
		middleware.RequestID(),
		middleware.CORS(allowedOrigins...),
	}
	if cfg.RequestMetrics != nil {
		chain = append(chain, cfg.RequestMetrics)
	}
	chain = append(chain,
		middleware.Logger(cfg.Logger),
		middleware.ErrorLogger(cfg.Logger),
		middleware.Recover(cfg.Logger),
		middleware.Context(),
		middleware.SwaggerBasicAuth(),
	)
	e.Use(chain...)
	return e
}

// Run mounts and starts the modules, serves HTTP until ctx is done or the server fails,
// then drains HTTP and stops the modules in reverse order.
func Run(ctx context.Context, cfg Config, modules ...Module) error {
	if cfg.Logger == nil {
		cfg.Logger = logger.NewZapLogger(nil)
	}
	log := cfg.Logger
	timeout := cfg.ShutdownTimeout
	if timeout <= 0 {
		timeout = defaultShutdownTimeout
	}

	e := NewServer(cfg)
	for _, m := range modules {
		m.Mount(e)
	}

	workerCtx, cancelWorkers := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelWorkers()

	started := make([]Module, 0, len(modules))
	// Stop lets in-flight work finish on a live context; cancelling comes after.
	stopAll := func() error {
		defer cancelWorkers()
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
		defer cancel()
		var errs []error
		for i := len(started) - 1; i >= 0; i-- {
			if err := started[i].Stop(stopCtx); err != nil {
				errs = append(errs, fmt.Errorf("stop %s: %w", started[i].Name(), err))
			}
		}
		return errors.Join(errs...)
	}

	for _, m := range modules {
		if err := m.Start(workerCtx); err != nil {
			return errors.Join(fmt.Errorf("start %s: %w", m.Name(), err), stopAll())
		}
		started = append(started, m)
	}

	serverErr := make(chan error, 1)
	go func() {
		log.Info("http server listening", logger.String("addr", cfg.Addr))
		if err := e.Start(cfg.Addr); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
		close(serverErr)
	}()

	var runErr error
	select {
	case err, ok := <-serverErr:
		if ok {
			runErr = fmt.Errorf("http server: %w", err)
		}
	case <-ctx.Done():
		log.Info("shutdown requested")
	}

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	if err := e.Shutdown(shutdownCtx); err != nil {
		runErr = errors.Join(runErr, fmt.Errorf("http shutdown: %w", err))
	}
	if err, ok := <-serverErr; ok {
		runErr = errors.Join(runErr, fmt.Errorf("http server: %w", err))
	}

	return errors.Join(runErr, stopAll())
}

func positiveDurationOr(v, fallback time.Duration) time.Duration {
	if v > 0 {
		return v
	}
	return fallback
}
