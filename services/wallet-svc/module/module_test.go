package module

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/app"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/worker"
)

func TestStopSafeWhenEmpty(t *testing.T) {
	if err := (&Module{}).Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestStopWithWorkersClosesSharedBusOnce(t *testing.T) {
	bus := messaging.NewMemoryBus()
	m := &Module{
		pub:              bus,
		sub:              bus,
		tradeWorker:      worker.NewTradeIngestionWorker(bus, nil, nil),
		withdrawalWorker: worker.NewWithdrawalStatusWorker(bus, nil, nil),
	}
	if err := m.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestDegradedModeServesNoRoutes(t *testing.T) {
	m := wire(nil, nil, nil, nil, nil, nil)
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	e := app.NewServer(app.Config{})
	m.Mount(e)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("degraded /health = %d, want 404 so probes fail", rec.Code)
	}
	if err := m.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}
