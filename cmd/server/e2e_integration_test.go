package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/app"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

func TestMonoservice_E2E_RouteIntegration(t *testing.T) {
	log := logger.NewZapLogger(nil)
	e := app.NewServer(app.Config{
		Logger: log,
	})

	// Mount health endpoint
	healthWrapper := &healthModuleWrapper{pool: nil}
	healthWrapper.Mount(e)

	// Verify health check route returns 503 when pool is nil
	t.Run("HealthCheck_NilPool_ReturnsDegraded", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("expected status 503 Service Unavailable, got %d", rec.Code)
		}
	})
}
