package http

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/config"
)

func TestSetupRoutes_SwaggerEnabledInDevelopment(t *testing.T) {
	app := fiber.New()
	cfg := &config.Config{
		Environment: "development",
		Server: config.ServerConfig{
			SwaggerPath: "/swagger",
		},
	}

	SetupRoutes(app, Handlers{}, nil, nil, nil, cfg)

	req := httptest.NewRequest(http.MethodGet, "/swagger/index.html", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK for swagger in development, got %d", resp.StatusCode)
	}
}

func TestSetupRoutes_SwaggerDisabledInProduction(t *testing.T) {
	app := fiber.New()
	cfg := &config.Config{
		Environment: "production",
		Server: config.ServerConfig{
			SwaggerPath: "/swagger",
		},
	}

	SetupRoutes(app, Handlers{}, nil, nil, nil, cfg)

	req := httptest.NewRequest(http.MethodGet, "/swagger/index.html", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("expected 404 Not Found for swagger in production, got %d", resp.StatusCode)
	}

	// Health check should still work in production
	healthReq := httptest.NewRequest(http.MethodGet, "/health", nil)
	healthResp, err := app.Test(healthReq)
	if err != nil {
		t.Fatalf("app.Test health failed: %v", err)
	}
	defer healthResp.Body.Close()

	if healthResp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK for /health in production, got %d", healthResp.StatusCode)
	}
}
