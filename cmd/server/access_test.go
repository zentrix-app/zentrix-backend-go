package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/app"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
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

// Access levels of docs/api/access-policy.md.
const (
	accessPublic      = "PUBLIC"
	accessInternal    = "INTERNAL"
	accessService     = "SERVICE"
	accessPartnerKey  = "PARTNER_KEY"
	accessMember      = "MEMBER"
	accessMemberSuper = "MEMBER_OR_SUPER"
	accessSignedIn    = "SIGNED_IN"
	accessAdmin       = "ADMIN"
	accessSuper       = "SUPER_ADMIN"

	policyFile       = "../../docs/api/access-policy.md"
	testServiceToken = "service-token-for-tests-0123456789"
)

var policyRow = regexp.MustCompile("^\\| ([A-Z]+) \\| `([^`]+)` \\| ([A-Z_]+) \\|")

// readPolicy returns "METHOD path" -> level.
func readPolicy(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(policyFile)
	if err != nil {
		t.Fatal(err)
	}
	policy := map[string]string{}
	for line := range strings.Lines(string(raw)) {
		if m := policyRow.FindStringSubmatch(line); m != nil {
			policy[m[1]+" "+m[2]] = m[3]
		}
	}
	return policy
}

// fullServer mounts every module the way main does and returns a signer for its tokens.
func fullServer(t *testing.T, pool *pgxpool.Pool) (*echo.Echo, *security.JWTManager) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, security.MinRSABitLength)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	priv := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	for k, v := range map[string]string{
		"APP_ENV": "local", "AUTH_JWT_PRIVATE_KEY": priv, "AUTH_JWT_PRIVATE_KEY_FILE": "", "AUTH_JWT_PUBLIC_KEY_FILE": "",
		"AUTH_JWT_PUBLIC_KEY": string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})), "AUTH_JWT_KEY_ID": security.DefaultKeyID,
		"DATA_ENCRYPTION_KEY": "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=", "EMAIL_SERVICE_TOKEN": testServiceToken, "PAYOUT_LEDGER_TOKEN": testServiceToken,
		"EMAIL_PROVIDER": "mock", "CHAIN_MODE": "mock", "REDIS_ENABLED": "false", "ANTHROPIC_API_KEY": "",
	} {
		t.Setenv(k, v)
	}
	log := logger.NewNopLogger()
	bus := messaging.NewMemoryBus(log)
	metrics := telemetry.NewMetrics("access_test")
	must := func(m app.Module, err error) app.Module {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	e := app.NewServer(app.Config{Logger: log, AllowedOrigins: []string{}})
	for _, m := range []app.Module{
		must(authModule.New(authModule.WithDatabase(pool), authModule.WithMetrics(metrics), authModule.WithLogger(log))),
		must(walletModule.New(walletModule.WithDatabase(pool), walletModule.WithBus(bus, bus), walletModule.WithMetrics(metrics), walletModule.WithLogger(log))),
		must(payoutModule.New(payoutModule.WithDatabase(pool), payoutModule.WithBus(bus, bus), payoutModule.WithMetrics(metrics), payoutModule.WithLogger(log))),
		must(notifModule.New(notifModule.WithSubscriber(bus), notifModule.WithDatabase(pool), notifModule.WithLogger(log))),
		must(adminModule.New(adminModule.WithDatabase(pool), adminModule.WithLogger(log))),
		must(aiModule.New(aiModule.WithDatabase(pool), aiModule.WithLogger(log))),
		must(partnerModule.New(partnerModule.WithDatabase(pool), partnerModule.WithSubscriber(bus), partnerModule.WithLogger(log))),
		must(complianceModule.New(complianceModule.WithDatabase(pool), complianceModule.WithPublisher(bus), complianceModule.WithMetrics(metrics), complianceModule.WithLogger(log))),
		&healthModuleWrapper{pool: pool, log: log},
		newInvariantMetricsModule(nil, metrics, log),
		&swaggerPortalModuleWrapper{},
	} {
		m.Mount(e)
	}
	signer, err := security.NewJWTManager(security.JWTConfig{PrivateKeyPEM: priv, KeyID: security.DefaultKeyID})
	if err != nil {
		t.Fatal(err)
	}
	return e, signer
}

// routeKeys lists "METHOD path" of every real route.
func routeKeys(e *echo.Echo) []string {
	seen := map[string]bool{}
	for _, r := range e.Routes() {
		if r.Method != echo.RouteNotFound {
			seen[r.Method+" "+r.Path] = true
		}
	}
	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func send(e *echo.Echo, key, token, body string, fill *strings.Replacer) int {
	method, path, _ := strings.Cut(key, " ")
	req := httptest.NewRequest(method, fill.Replace(path), strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	if token != "" {
		req.Header.Set(echo.HeaderAuthorization, "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec.Code
}

// A new route fails here until its access level is written in the policy; no route but the public ones answers strangers.
func TestAccessPolicy_CoversEveryRouteAndRefusesStrangers(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://nobody@127.0.0.1:1/none") // never dialled
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	e, signer := fullServer(t, pool)
	refresh, err := signer.GenerateAdminRefreshToken("00000000-0000-0000-0000-000000000001", "SUPER_ADMIN")
	if err != nil {
		t.Fatal(err)
	}
	policy, keys := readPolicy(t), routeKeys(e)
	fill := strings.NewReplacer(":", "")
	for _, key := range keys {
		level, ok := policy[key]
		if !ok {
			t.Errorf("%s has no access level in %s", key, policyFile)
			continue
		}
		delete(policy, key)
		if level == accessPublic || level == accessInternal {
			continue
		}
		for name, token := range map[string]string{"no token": "", "garbage": "garbage", "refresh token": refresh} {
			if got := send(e, key, token, "{}", fill); got != http.StatusUnauthorized {
				t.Errorf("%s with %s: %d, want 401", key, name, got)
			}
		}
	}
	for key := range policy {
		t.Errorf("%s is in %s but not in the server", key, policyFile)
	}
}
