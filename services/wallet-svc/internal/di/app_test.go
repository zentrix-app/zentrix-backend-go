package di

import (
	"testing"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/worker"
)

func TestApp_StopSafeWhenNil(t *testing.T) {
	app := &App{}
	// Calling Stop on empty/nil app must not panic
	app.Stop()
}

func TestApp_StopWithWorkers(t *testing.T) {
	bus := messaging.NewMemoryBus()
	tradeWorker := worker.NewTradeIngestionWorker(bus, nil, nil)
	withdrawalWorker := worker.NewWithdrawalStatusWorker(bus, nil, nil)

	app := &App{
		TradeWorker:      tradeWorker,
		WithdrawalWorker: withdrawalWorker,
	}

	app.Stop()
}

func TestInitApp_DegradedMode(t *testing.T) {
	app := InitApp(nil, nil, nil, nil, nil, nil)
	if app == nil || app.Echo == nil {
		t.Fatal("expected non-nil app and Echo in degraded mode")
	}
	app.Stop()
}
