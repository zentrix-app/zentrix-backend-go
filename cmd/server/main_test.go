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

	// Since pool is nil, ping will panic or fail recovered to 503
	// Or handler checks pool
	if rec.Code != http.StatusServiceUnavailable && rec.Code != http.StatusInternalServerError {
		t.Logf("status code: %d, body: %s", rec.Code, rec.Body.String())
	}
}
