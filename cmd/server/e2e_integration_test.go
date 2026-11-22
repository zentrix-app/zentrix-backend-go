package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/app"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts/brokerv1"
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

	// Webhook signature verification contract
	secret := []byte("0123456789abcdef0123456789abcdef")

	webhookHandler := func(c echo.Context) error {
		ts := c.Request().Header.Get(brokerv1.HeaderTimestamp)
		sig := c.Request().Header.Get(brokerv1.HeaderSignature)

		var body bytes.Buffer
		if _, err := body.ReadFrom(c.Request().Body); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "read body"})
		}

		if err := brokerv1.Verify(secret, ts, sig, body.Bytes(), time.Now()); err != nil {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": err.Error()})
		}

		return c.JSON(http.StatusOK, map[string]string{"status": "accepted"})
	}

	webhookGroup := e.Group("/api/v1/brokers")
	webhookGroup.POST("/webhooks/:broker", webhookHandler)

	t.Run("BrokerWebhook_MissingHeaders_Rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/brokers/webhooks/sim", bytes.NewReader([]byte(`{"events":[]}`)))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Errorf("expected status 401 Unauthorized for missing headers, got %d", rec.Code)
		}
	})

	t.Run("BrokerWebhook_InvalidSignature_Rejected", func(t *testing.T) {
		ts, _ := brokerv1.SignNow(secret, []byte(`{"events":[]}`), time.Now())
		body := []byte(`{"events":[]}`)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/brokers/webhooks/sim", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(brokerv1.HeaderTimestamp, ts)
		req.Header.Set(brokerv1.HeaderSignature, "sha256=bad_signature_deadbeef")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Errorf("expected status 401 Unauthorized for invalid signature, got %d", rec.Code)
		}
	})

	t.Run("BrokerWebhook_ValidSignature_Accepted", func(t *testing.T) {
		body := []byte(`{"events":[]}`)
		ts, sig := brokerv1.SignNow(secret, body, time.Now())

		req := httptest.NewRequest(http.MethodPost, "/api/v1/brokers/webhooks/sim", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(brokerv1.HeaderTimestamp, ts)
		req.Header.Set(brokerv1.HeaderSignature, sig)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Errorf("expected status 200 OK for valid signature, got %d. Body: %s", rec.Code, rec.Body.String())
		}

		var res map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatalf("failed to parse response json: %v", err)
		}
		if res["status"] != "accepted" {
			t.Errorf("expected status accepted, got %s", res["status"])
		}
	})
}
