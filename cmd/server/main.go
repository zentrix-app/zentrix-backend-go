// Package main starts the unified Zentrix Monoservice application,
// hosting auth, wallet, payout, and notification modules in a single process.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/app"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/config"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	adminModule "github.com/zentrix-app/zentrix-backend-go/services/admin-svc/module"
	aiModule "github.com/zentrix-app/zentrix-backend-go/services/ai-svc/module"
	authModule "github.com/zentrix-app/zentrix-backend-go/services/auth-svc/module"
	complianceModule "github.com/zentrix-app/zentrix-backend-go/services/compliance-svc/module"
	notifModule "github.com/zentrix-app/zentrix-backend-go/services/notification-svc/module"
	partnerModule "github.com/zentrix-app/zentrix-backend-go/services/partner-svc/module"
	payoutModule "github.com/zentrix-app/zentrix-backend-go/services/payout-svc/module"
	walletModule "github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/module"
)

func main() {
	startedAt := time.Now().UTC()
	appEnv := getEnv("APP_ENV", "development")
	if strings.EqualFold(appEnv, "local") || strings.EqualFold(appEnv, "development") {
		if err := godotenv.Load(); err != nil {
			if err := godotenv.Load("../.env"); err != nil {
				_ = godotenv.Load("../../.env")
			}
		}
		appEnv = getEnv("APP_ENV", appEnv)
	}

	logFormat := "console"
	if !strings.EqualFold(appEnv, "local") && !strings.EqualFold(appEnv, "development") {
		logFormat = "json"
	}
	logCfg := logger.LoggerConfig{
		Level:  getEnv("LOG_LEVEL", "info"),
		Stdout: true,
		StSkip: 1,
		Format: logFormat,
	}
	appLogger := logger.NewZapLogger(logger.InitLogger(logCfg))
	appLogger.Info("initializing Zentrix Modular Monoservice...", logger.String("env", appEnv))

	dbPassword, err := resolveDBPassword(appEnv, getEnv("DB_PASSWORD", ""))
	if err != nil {
		log.Fatal(err)
	}
	dbConfig := database.DatabaseConfig{
		Host:               getEnv("DB_HOST", "127.0.0.1"),
		Port:               getEnv("DB_PORT", "5433"),
		User:               getEnv("DB_USER", "admin"),
		Password:           dbPassword,
		DBName:             getEnv("DB_NAME", "zentrix"),
		SSLMode:            getEnv("DB_SSLMODE", "disable"),
		MaxOpenConns:       getIntEnv("DB_MAX_OPEN_CONNS", defaultMaxOpenConns),
		MaxIdleConns:       getIntEnv("DB_MAX_IDLE_CONNS", 20),
		ConnMaxLifetime:    1 * time.Hour,
		SlowQueryThreshold: time.Duration(getIntEnv("DB_SLOW_QUERY_MS", 200)) * time.Millisecond,
		Logger:             appLogger,
	}

	initCtx, cancelInit := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelInit()

	sharedPool, err := database.InitDatabase(initCtx, dbConfig)
	if err != nil {
		log.Fatalf("failed to connect shared database: %v", err)
	}
	defer func() {
		_ = database.CloseDatabase(sharedPool)
	}()
	appLogger.Info("connected to shared PostgreSQL database",
		logger.String("host", dbConfig.Host),
		logger.String("port", dbConfig.Port),
		logger.String("dbname", dbConfig.DBName),
	)

	bootstrapTenant(initCtx, sharedPool, resolveTenantBootstrap(appLogger), appLogger)

	sharedBus := messaging.NewMemoryBus(appLogger).WithOptions(
		messaging.WithSyncDispatch(true),
		messaging.WithHandlerTimeout(35*time.Second),
	)
	defer func() {
		_ = sharedBus.Close()
	}()
	appLogger.Info("using shared in-memory event bus with synchronous outbox dispatch for inter-module domain events")

	sharedMetrics := telemetry.NewMetrics("zentrix_server")

	authMod, err := authModule.New(
		authModule.WithDatabase(sharedPool),
		authModule.WithMetrics(sharedMetrics),
		authModule.WithLogger(appLogger),
	)
	if err != nil {
		log.Fatalf("failed to initialize auth module: %v", err)
	}

	payoutMod, err := payoutModule.New(
		payoutModule.WithDatabase(sharedPool),
		payoutModule.WithBus(sharedBus, sharedBus),
		payoutModule.WithMetrics(sharedMetrics),
		payoutModule.WithLogger(appLogger),
	)
	if err != nil {
		log.Fatalf("failed to initialize payout module: %v", err)
	}

	// Set below, before any worker or request runs: admin reports on wallet, and wallet asks admin about statements.
	var adminMod *adminModule.Module
	walletMod, err := walletModule.New(
		walletModule.WithDatabase(sharedPool),
		walletModule.WithBus(sharedBus, sharedBus),
		walletModule.WithMetrics(sharedMetrics),
		walletModule.WithLogger(appLogger),
		walletModule.WithPayoutLimit(payoutMod.MaxPayoutAmount),
		walletModule.WithRequiredConfirmations(payoutMod.RequiredConfirmations()),
		walletModule.WithRefundCheck(payoutMod.CheckRefund),
		walletModule.WithPaymentCheck(payoutMod.CheckPayment),
		walletModule.WithAddressScreen(payoutMod.ScreenAddress),
		walletModule.WithDeposits(payoutMod.Deposits()),
		walletModule.WithStatementCheck(func(ctx context.Context, tenantID uuid.UUID, days []string) ([]string, error) {
			return adminMod.StatementMismatches(ctx, tenantID, days)
		}),
	)
	if err != nil {
		log.Fatalf("failed to initialize wallet module: %v", err)
	}

	notifMod, err := notifModule.New(
		notifModule.WithSubscriber(sharedBus),
		notifModule.WithDatabase(sharedPool),
		notifModule.WithMetrics(sharedMetrics),
		notifModule.WithLogger(appLogger),
	)
	if err != nil {
		log.Fatalf("failed to initialize notification module: %v", err)
	}

	adminMod, err = adminModule.New(
		adminModule.WithDatabase(sharedPool),
		adminModule.WithVaultBalance(payoutMod.VaultAvailable),
		adminModule.WithDeposits(payoutMod.Deposits()),
		adminModule.WithSystem(func() adminModule.SystemInfo {
			guards := walletMod.WithdrawalGuards()
			return adminModule.SystemInfo{
				Environment: appEnv,
				Commit:      os.Getenv(commitEnv),
				StartedAt:   startedAt,
				EmailSender: notifMod.EmailSender(),
				Withdrawals: adminModule.WithdrawalPolicy{
					MaxAmount:             decimal.Min(guards.MaxAmount, payoutMod.MaxPayoutAmount()),
					ApprovalThreshold:     guards.ApprovalThreshold,
					OperatorApprovalMax:   guards.OperatorApprovalMax,
					WalletCooldownSeconds: int64(guards.WalletCooldown.Seconds()),
					RequiredConfirmations: payoutMod.RequiredConfirmations(),
				},
			}
		}, os.Getenv("PROMETHEUS_URL")),
		adminModule.WithLogger(appLogger),
	)
	if err != nil {
		log.Fatalf("failed to initialize admin module: %v", err)
	}

	aiMod, err := aiModule.New(aiModule.WithDatabase(sharedPool), aiModule.WithMetrics(sharedMetrics), aiModule.WithLogger(appLogger))
	if err != nil {
		log.Fatalf("failed to initialize ai module: %v", err)
	}

	partnerMod, err := partnerModule.New(
		partnerModule.WithDatabase(sharedPool),
		partnerModule.WithSubscriber(sharedBus),
		partnerModule.WithMetrics(sharedMetrics),
		partnerModule.WithLogger(appLogger),
	)
	if err != nil {
		log.Fatalf("failed to initialize partner module: %v", err)
	}

	complianceMod, err := complianceModule.New(
		complianceModule.WithDatabase(sharedPool),
		complianceModule.WithPublisher(sharedBus),
		complianceModule.WithMetrics(sharedMetrics),
		complianceModule.WithLogger(appLogger),
	)
	if err != nil {
		log.Fatalf("failed to initialize compliance module: %v", err)
	}

	serverPort := getEnv("PORT", getEnv("SERVER_PORT", "8080"))
	if serverPort[0] != ':' {
		serverPort = ":" + serverPort
	}

	allowedOrigins := config.GetArray("CORS_ALLOWED_ORIGINS", nil)
	if len(allowedOrigins) > 0 {
		appLogger.Info("configured CORS allowed origins",
			logger.Any("origins", allowedOrigins),
		)
	} else {
		appLogger.Warn("CORS_ALLOWED_ORIGINS is empty, cross-origin browser requests will be rejected")
	}

	cfg := app.Config{
		Addr:            serverPort,
		ReadBufferSize:  16384,
		ShutdownTimeout: 10 * time.Second,
		Logger:          appLogger,
		RequestMetrics:  sharedMetrics.Middleware(),
		AllowedOrigins:  allowedOrigins,
	}

	monolithHealthWrapper := &healthModuleWrapper{
		pool: sharedPool,
		log:  appLogger,
	}
	monolithMetricsWrapper := newInvariantMetricsModule(sharedPool, sharedMetrics, appLogger)
	monolithSwaggerPortal := &swaggerPortalModuleWrapper{}
	businessMetrics, err := newBusinessMetricsModule(sharedPool, sharedMetrics, adminMod.NoticeCounts, payoutMod.VaultAvailable, appLogger)
	if err != nil {
		log.Fatalf("failed to register business metrics: %v", err)
	}

	appLogger.Info("all 8 modules wired successfully, starting server...",
		logger.String("addr", cfg.Addr),
	)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := app.Run(ctx, cfg,
		authMod,
		// Before walletMod: the bus refuses an event nobody subscribed to yet, and wallet's outbox workers publish partner events.
		partnerMod,
		walletMod,
		payoutMod,
		notifMod,
		adminMod,
		aiMod,
		// After notifMod, for the same reason: its worker publishes member notices.
		complianceMod,
		monolithHealthWrapper,
		monolithMetricsWrapper,
		businessMetrics,
		monolithSwaggerPortal,
	); err != nil {
		log.Fatalf("server stopped with error: %v", err)
	}

	appLogger.Info("Zentrix Monoservice gracefully stopped")
}

// commitEnv is set when the image is built. The admin console is deployed only after this commit, see its REQUIRED_BACKEND.
const commitEnv = "GIT_COMMIT"

// healthModuleWrapper provides an authoritative health endpoint for the monolith.
type healthModuleWrapper struct {
	pool *pgxpool.Pool
	log  logger.Logger
}

func (h *healthModuleWrapper) Name() string { return "health-gateway" }

func (h *healthModuleWrapper) Mount(e *echo.Echo) {
	e.GET("/health", func(c echo.Context) error {
		if h.pool == nil {
			return c.JSON(http.StatusServiceUnavailable, map[string]any{
				"status":   "DEGRADED",
				"database": "UNAVAILABLE",
				"mode":     "monoservice",
				"time":     time.Now().UTC().Format(time.RFC3339),
			})
		}
		ctx, cancel := context.WithTimeout(c.Request().Context(), 2*time.Second)
		defer cancel()
		if err := h.pool.Ping(ctx); err != nil {
			if h.log != nil {
				h.log.Warn("healthcheck database ping failed", logger.Error(err))
			}
			return c.JSON(http.StatusServiceUnavailable, map[string]any{
				"status":   "DEGRADED",
				"database": "DOWN",
				"mode":     "monoservice",
				"time":     time.Now().UTC().Format(time.RFC3339),
			})
		}
		return c.JSON(http.StatusOK, map[string]any{
			"status":   "UP",
			"database": "UP",
			"mode":     "monoservice",
			"commit":   os.Getenv(commitEnv),
			"modules":  []string{"auth", "wallet", "payout", "notification", "admin", "ai", "partner", "compliance"},
			"time":     time.Now().UTC().Format(time.RFC3339),
		})
	})
}

func (h *healthModuleWrapper) Start(context.Context) error { return nil }
func (h *healthModuleWrapper) Stop(context.Context) error  { return nil }

// swaggerPortalModuleWrapper provides a unified Swagger documentation dashboard for the monolith.
type swaggerPortalModuleWrapper struct{}

func (s *swaggerPortalModuleWrapper) Name() string { return "swagger-portal" }

func (s *swaggerPortalModuleWrapper) Mount(e *echo.Echo) {
	renderPortal := func(c echo.Context) error {
		html := `<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    <title>Zentrix API Documentation Portal</title>
    <style>
        :root { --bg: #0f172a; --card: #1e293b; --text: #f8fafc; --muted: #94a3b8; --accent: #38bdf8; --border: #334155; }
        body { font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif; background: var(--bg); color: var(--text); margin: 0; padding: 2rem; display: flex; justify-content: center; }
        .container { max-width: 800px; width: 100%; }
        header { margin-bottom: 2rem; border-bottom: 1px solid var(--border); padding-bottom: 1.5rem; }
        h1 { font-size: 2rem; margin: 0 0 0.5rem 0; color: #fff; }
        p { color: var(--muted); margin: 0; }
        .grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(320px, 1fr)); gap: 1rem; }
        .card { background: var(--card); border: 1px solid var(--border); border-radius: 8px; padding: 1.5rem; text-decoration: none; color: inherit; transition: transform 0.15s, border-color 0.15s; display: flex; flex-direction: column; justify-content: space-between; }
        .card:hover { transform: translateY(-2px); border-color: var(--accent); }
        .card h2 { font-size: 1.25rem; margin: 0 0 0.5rem 0; color: var(--accent); }
        .card p { font-size: 0.875rem; color: var(--muted); margin-bottom: 1rem; line-height: 1.4; }
        .badge { align-self: flex-start; font-size: 0.75rem; font-weight: 600; padding: 0.25rem 0.5rem; border-radius: 4px; background: rgba(56, 189, 248, 0.1); color: var(--accent); border: 1px solid rgba(56, 189, 248, 0.2); }
    </style>
</head>
<body>
    <div class="container">
        <header>
            <h1>Zentrix Modular Monolith API Docs</h1>
            <p>Unified Swagger API specifications for Zentrix backend bounded contexts.</p>
        </header>
        <div class="grid">
            <a class="card" href="/swagger/auth/index.html">
                <div>
                    <h2>Auth Service API</h2>
                    <p>Identity, OAuth2/OIDC Broker SSO, Admin 2FA (TOTP), and RS256 JWT lifecycle.</p>
                </div>
                <span class="badge">Open Swagger UI &rarr;</span>
            </a>
            <a class="card" href="/swagger/wallet/index.html">
                <div>
                    <h2>Wallet Service API</h2>
                    <p>Balance, Financial Ledger (6-decimal floor), Outbox Withdrawals, Payout Wallets.</p>
                </div>
                <span class="badge">Open Swagger UI &rarr;</span>
            </a>
            <a class="card" href="/swagger/payout/index.html">
                <div>
                    <h2>Payout Service API</h2>
                    <p>Blockchain EVM Hot Wallet, BEP-20 USDT Broadcast, 15 Blocks Confirmations.</p>
                </div>
                <span class="badge">Open Swagger UI &rarr;</span>
            </a>
            <a class="card" href="/swagger/notification/index.html">
                <div>
                    <h2>Notification Service API</h2>
                    <p>Security Alerts, Transaction Confirmations, In-process Event Handlers.</p>
                </div>
                <span class="badge">Open Swagger UI &rarr;</span>
            </a>
            <a class="card" href="/swagger/admin/index.html">
                <div>
                    <h2>Admin Service API</h2>
                    <p>Tenants, Operations, Reconciliation, Billing and Feature Flags for the admin console.</p>
                </div>
                <span class="badge">Open Swagger UI &rarr;</span>
            </a>
            <a class="card" href="/swagger/partner/index.html">
                <div>
                    <h2>Partner Service API</h2>
                    <p>Read-only API for brokers, API Keys, Signed Webhooks and Delivery Retries.</p>
                </div>
                <span class="badge">Open Swagger UI &rarr;</span>
            </a>
            <a class="card" href="/swagger/compliance/index.html">
                <div>
                    <h2>Compliance Service API</h2>
                    <p>KYC Submission and Review, Support Tickets.</p>
                </div>
                <span class="badge">Open Swagger UI &rarr;</span>
            </a>
            <a class="card" href="/swagger/ai/index.html">
                <div>
                    <h2>AI Service API</h2>
                    <p>Cashflow Briefing and Chat.</p>
                </div>
                <span class="badge">Open Swagger UI &rarr;</span>
            </a>
        </div>
    </div>
</body>
</html>`
		return c.HTML(http.StatusOK, html)
	}

	e.GET("/", func(c echo.Context) error {
		accept := c.Request().Header.Get("Accept")
		swaggerEnabled := middleware.IsSwaggerEnabled()
		if strings.Contains(accept, "application/json") || !swaggerEnabled {
			resp := map[string]any{
				"name":    "Zentrix Modular Monolith API Gateway",
				"status":  "UP",
				"health":  "/health",
				"version": "v1",
			}
			if swaggerEnabled {
				resp["docs"] = "/swagger/index.html"
			}
			return c.JSON(http.StatusOK, resp)
		}
		return c.Redirect(http.StatusFound, "/swagger/index.html")
	})

	e.GET("/swagger", renderPortal)
	e.GET("/swagger/", renderPortal)
	e.GET("/swagger/index.html", renderPortal)
}

func (s *swaggerPortalModuleWrapper) Start(context.Context) error { return nil }
func (s *swaggerPortalModuleWrapper) Stop(context.Context) error  { return nil }

type tenantBootstrapConfig struct {
	TenantID           uuid.UUID
	BrokerCode         string
	BrokerName         string
	SSOIssuer          string
	SSOClientID        string
	SSOClientSecretEnc string
	Valid              bool
}

// resolveTenantBootstrap reads the tenant to create on first start; without a complete one nothing is created.
func resolveTenantBootstrap(log logger.Logger) tenantBootstrapConfig {
	env := func(key string) string { return strings.TrimSpace(getEnv(key, "")) }

	cfg := tenantBootstrapConfig{
		BrokerCode:         strings.ToLower(env("BROKER_CODE")),
		BrokerName:         env("BROKER_NAME"),
		SSOIssuer:          env("SSO_ISSUER"),
		SSOClientID:        env("SSO_CLIENT_ID"),
		SSOClientSecretEnc: env("SSO_CLIENT_SECRET_ENC"),
	}
	tenantID, err := uuid.Parse(env("TENANT_ID"))
	if err != nil || cfg.BrokerCode == "" || cfg.BrokerName == "" {
		log.Warn("tenant bootstrap skipped: set TENANT_ID (a UUID), BROKER_CODE and BROKER_NAME to create the tenant from ENV")
		return tenantBootstrapConfig{}
	}
	cfg.TenantID, cfg.Valid = tenantID, true
	return cfg
}

// bootstrapTenant creates the env tenant on first start; later it fills SSO only as one unit while issuer,
// client id and secret are all empty, so an env secret is never paired with an issuer an admin set.
func bootstrapTenant(ctx context.Context, pool *pgxpool.Pool, cfg tenantBootstrapConfig, log logger.Logger) {
	if !cfg.Valid || pool == nil {
		return
	}

	var ownerID uuid.UUID
	err := pool.QueryRow(ctx, "SELECT id FROM tenants WHERE LOWER(code) = LOWER($1)", cfg.BrokerCode).Scan(&ownerID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		log.Error("tenant bootstrap skipped: cannot look up BROKER_CODE", logger.Error(err))
		return
	}
	if err == nil && ownerID != cfg.TenantID {
		log.Error("tenant bootstrap skipped: BROKER_CODE belongs to another tenant, fix TENANT_ID or BROKER_CODE",
			logger.String("broker_code", cfg.BrokerCode),
			logger.String("env_tenant_id", cfg.TenantID.String()),
			logger.String("owner_tenant_id", ownerID.String()),
		)
		return
	}

	tag, err := pool.Exec(ctx, `
		INSERT INTO tenants (id, code, name, status, sso_issuer, sso_client_id, sso_client_secret_enc, created_at, updated_at)
		VALUES ($1, $2, $3, 'ACTIVE', $4, $5, $6, NOW(), NOW())
		ON CONFLICT (id) DO UPDATE
		SET sso_issuer = EXCLUDED.sso_issuer,
		    sso_client_id = EXCLUDED.sso_client_id,
		    sso_client_secret_enc = EXCLUDED.sso_client_secret_enc,
		    updated_at = NOW()
		WHERE COALESCE(tenants.sso_issuer, '') = '' AND COALESCE(tenants.sso_client_id, '') = ''
		  AND COALESCE(tenants.sso_client_secret_enc, '') = ''
		  AND (EXCLUDED.sso_issuer <> '' OR EXCLUDED.sso_client_id <> '' OR EXCLUDED.sso_client_secret_enc <> '')
	`, cfg.TenantID, cfg.BrokerCode, cfg.BrokerName, cfg.SSOIssuer, cfg.SSOClientID, cfg.SSOClientSecretEnc)
	if err != nil {
		log.Error("failed to bootstrap tenant from ENV", logger.Error(err))
		return
	}

	log.Info("tenant bootstrap checked",
		logger.String("tenant_id", cfg.TenantID.String()),
		logger.Bool("changed", tag.RowsAffected() > 0),
	)
}

// devDBPassword is the local docker-compose password; production must never use it.
const devDBPassword = "admin123"

// defaultMaxOpenConns lets blue and green run together during a deploy, next to the migration (10) and the exporter,
// within PostgreSQL's default max_connections of 100.
const defaultMaxOpenConns = 40

// resolveDBPassword applies the dev default outside production and refuses it in production.
func resolveDBPassword(env, password string) (string, error) {
	if !strings.EqualFold(env, "production") {
		if password == "" {
			return devDBPassword, nil
		}
		return password, nil
	}
	if password == "" || password == devDBPassword {
		return "", errors.New("production requires a non-default DB_PASSWORD")
	}
	return password, nil
}

// Forwarding helpers to shared pkg/core/config
func getEnv(key, defaultVal string) string {
	return config.Get(key, defaultVal)
}

func getIntEnv(key string, defaultVal int) int {
	return config.GetInt(key, defaultVal)
}
