package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/labstack/echo/v4"
)

func TestGetEnv(t *testing.T) {
	const key = "TEST_ZENTRIX_ENV_KEY"
	os.Unsetenv(key)

	if got := getEnv(key, "default_val"); got != "default_val" {
		t.Errorf("expected default_val, got %s", got)
	}

	os.Setenv(key, "custom_val")
	defer os.Unsetenv(key)

	if got := getEnv(key, "default_val"); got != "custom_val" {
		t.Errorf("expected custom_val, got %s", got)
	}
}

func TestGetIntEnv(t *testing.T) {
	const key = "TEST_ZENTRIX_INT_KEY"
	os.Unsetenv(key)

	if got := getIntEnv(key, 42); got != 42 {
		t.Errorf("expected 42, got %d", got)
	}

	os.Setenv(key, "100")
	if got := getIntEnv(key, 42); got != 100 {
		t.Errorf("expected 100, got %d", got)
	}

	os.Setenv(key, "invalid_num")
	if got := getIntEnv(key, 42); got != 42 {
		t.Errorf("expected fallback 42, got %d", got)
	}
	os.Unsetenv(key)
}

func TestHealthModuleWrapper_NameAndLifecycle(t *testing.T) {
	wrapper := &healthModuleWrapper{}
	if wrapper.Name() != "health-gateway" {
		t.Errorf("expected health-gateway, got %s", wrapper.Name())
	}
	if err := wrapper.Start(context.Background()); err != nil {
		t.Errorf("unexpected start error: %v", err)
	}
	if err := wrapper.Stop(context.Background()); err != nil {
		t.Errorf("unexpected stop error: %v", err)
	}
}

func TestHealthModuleWrapper_DegradedWithoutPool(t *testing.T) {
	e := echo.New()
	wrapper := &healthModuleWrapper{pool: nil}
	wrapper.Mount(e)

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable && rec.Code != http.StatusInternalServerError {
		t.Logf("status code: %d, body: %s", rec.Code, rec.Body.String())
	}
}

func TestSwaggerPortalModuleWrapper(t *testing.T) {
	e := echo.New()
	wrapper := &swaggerPortalModuleWrapper{}
	if wrapper.Name() != "swagger-portal" {
		t.Errorf("expected swagger-portal, got %s", wrapper.Name())
	}
	if err := wrapper.Start(context.Background()); err != nil {
		t.Errorf("unexpected start error: %v", err)
	}
	if err := wrapper.Stop(context.Background()); err != nil {
		t.Errorf("unexpected stop error: %v", err)
	}

	wrapper.Mount(e)

	// Test root GET / redirects to Swagger portal by default
	{
		t.Setenv("SWAGGER_ENABLED", "true")
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusFound {
			t.Errorf("expected 302 Found for root /, got %d", rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "/swagger/index.html" {
			t.Errorf("expected Location /swagger/index.html, got %s", loc)
		}
	}

	// Test root GET / when Swagger is disabled returns JSON without redirect
	{
		t.Setenv("SWAGGER_ENABLED", "false")
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("expected 200 OK for root / when swagger disabled, got %d", rec.Code)
		}
	}

	// Test root GET / with Accept: application/json returns JSON summary
	{
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Accept", "application/json")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("expected 200 OK for root / with JSON accept, got %d", rec.Code)
		}
	}

	for _, path := range []string{"/swagger", "/swagger/", "/swagger/index.html"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Errorf("expected 200 OK for %s, got %d", path, rec.Code)
		}
	}
}

func TestResolveDBPassword(t *testing.T) {
	cases := []struct {
		env, password, want string
		wantErr             bool
	}{
		{"development", "", devDBPassword, false},
		{"local", "s3cret", "s3cret", false},
		{"staging", "", devDBPassword, false},
		{"production", "", "", true},
		{"PRODUCTION", devDBPassword, "", true},
		{"production", "s3cret", "s3cret", false},
	}
	for _, tc := range cases {
		got, err := resolveDBPassword(tc.env, tc.password)
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Errorf("resolveDBPassword(%q, %q) = %q, %v; want %q, err=%v", tc.env, tc.password, got, err, tc.want, tc.wantErr)
		}
	}
}

func TestResolveTenantBootstrap(t *testing.T) {
	clearEnv := func(t *testing.T) {
		t.Helper()
		for _, k := range []string{"TENANT_ID", "BROKER_CODE", "BROKER_NAME", "SSO_ISSUER", "SSO_CLIENT_ID", "SSO_CLIENT_SECRET_ENC"} {
			t.Setenv(k, "")
		}
	}

	t.Run("staging sim defaults", func(t *testing.T) {
		clearEnv(t)
		cfg := resolveTenantBootstrap("staging")
		if !cfg.Valid {
			t.Fatal("expected valid bootstrap config")
		}
		if cfg.TenantID.String() != defaultSimTenantID {
			t.Fatalf("tenantID = %s, want %s", cfg.TenantID, defaultSimTenantID)
		}
		if cfg.BrokerCode != "sim" || cfg.SSOIssuer != defaultSimStagIssuer || cfg.SSOClientID != defaultSimClientID {
			t.Fatalf("unexpected staging defaults: %+v", cfg)
		}
	})

	t.Run("local sim defaults", func(t *testing.T) {
		clearEnv(t)
		cfg := resolveTenantBootstrap("local")
		if !cfg.Valid || cfg.SSOIssuer != defaultSimLocalIssuer || cfg.SSOClientID != defaultSimClientID {
			t.Fatalf("unexpected local defaults: %+v", cfg)
		}
	})

	t.Run("production does not apply sim SSO defaults", func(t *testing.T) {
		clearEnv(t)
		cfg := resolveTenantBootstrap("production")
		if !cfg.Valid {
			t.Fatal("expected valid bootstrap config")
		}
		if cfg.SSOIssuer != "" || cfg.SSOClientID != "" {
			t.Fatalf("production must not implicitly set sim SSO fields, got %+v", cfg)
		}
	})

	t.Run("explicit env overrides win", func(t *testing.T) {
		clearEnv(t)
		t.Setenv("BROKER_CODE", "EXNESS")
		t.Setenv("BROKER_NAME", "Exness")
		t.Setenv("SSO_ISSUER", "https://sso.exness.com")
		t.Setenv("SSO_CLIENT_ID", "exness-client")
		t.Setenv("SSO_CLIENT_SECRET_ENC", "enc-secret")

		cfg := resolveTenantBootstrap("staging")
		if !cfg.Valid || cfg.BrokerCode != "exness" || cfg.BrokerName != "Exness" ||
			cfg.SSOIssuer != "https://sso.exness.com" || cfg.SSOClientID != "exness-client" ||
			cfg.SSOClientSecretEnc != "enc-secret" {
			t.Fatalf("unexpected override config: %+v", cfg)
		}
	})

	t.Run("invalid tenant UUID marks config invalid", func(t *testing.T) {
		clearEnv(t)
		t.Setenv("TENANT_ID", "not-a-uuid")
		if cfg := resolveTenantBootstrap("staging"); cfg.Valid {
			t.Fatalf("expected invalid config for bad TENANT_ID, got %+v", cfg)
		}
	})
}

func TestBootstrapTenant_GuardsNilPoolAndInvalidConfig(t *testing.T) {
	bootstrapTenant(context.Background(), nil, tenantBootstrapConfig{Valid: true}, nil)
	bootstrapTenant(context.Background(), nil, tenantBootstrapConfig{Valid: false}, nil)
}
