package module

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/app"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/worker"
)

type fakeOutboxRepo struct {
	mu      sync.Mutex
	service string
	msgs    []*database.OutboxMessage
}

func (f *fakeOutboxRepo) Save(context.Context, database.DBTX, *database.OutboxMessage) error {
	return nil
}

func (f *fakeOutboxRepo) SaveBatch(context.Context, database.DBTX, []*database.OutboxMessage) error {
	return nil
}

func (f *fakeOutboxRepo) PublishPending(ctx context.Context, service string, _ int, publish database.PublishFunc) (database.BatchResult, error) {
	f.mu.Lock()
	f.service = service
	batch := f.msgs
	f.msgs = nil
	f.mu.Unlock()

	var res database.BatchResult
	for _, msg := range batch {
		if err := publish(ctx, msg); err != nil {
			res.Failed++
			continue
		}
		res.Published++
	}
	return res, nil
}

func (f *fakeOutboxRepo) DeletePublished(context.Context, string, time.Time, int) (int64, error) {
	return 0, nil
}

func (f *fakeOutboxRepo) GetOutboxStats(context.Context, string) (int64, int64, error) {
	return 0, 0, nil
}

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
		tradeWorker:      worker.NewTradeIngestionWorker(bus, nil, nil, nil),
		withdrawalWorker: worker.NewWithdrawalStatusWorker(bus, nil, nil),
	}
	if err := m.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestDegradedModeServesNoRoutes(t *testing.T) {
	m := wire(nil, nil, nil, nil, nil, nil, settlementDeps{}, nil)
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

func TestBrokerOutboxWorkerDispatchesRebateEvents(t *testing.T) {
	bus := messaging.NewMemoryBus().WithOptions(messaging.WithSyncDispatch(true))
	defer bus.Close()

	received := make(chan []byte, 1)
	if err := bus.Subscribe(context.Background(), contracts.TopicRebateEvents, "test-group", func(_ context.Context, _ string, payload []byte) error {
		received <- payload
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	repo := &fakeOutboxRepo{
		msgs: []*database.OutboxMessage{
			{
				Service: contracts.ServiceBroker,
				Topic:   contracts.TopicRebateEvents,
				Key:     "tenant:acc",
				Payload: []byte(`{"type":"TRADE_CLOSED"}`),
			},
		},
	}

	m := &Module{
		pub:                bus,
		sub:                bus,
		brokerOutboxWorker: database.NewOutboxWorker(contracts.ServiceBroker, repo, bus, nil, nil, 10*time.Millisecond),
	}
	m.brokerOutboxWorker.Start(context.Background())

	select {
	case got := <-received:
		if string(got) != `{"type":"TRADE_CLOSED"}` {
			t.Fatalf("payload = %s, want {\"type\":\"TRADE_CLOSED\"}", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for broker outbox event")
	}

	repo.mu.Lock()
	gotSvc := repo.service
	repo.mu.Unlock()
	if gotSvc != contracts.ServiceBroker {
		t.Fatalf("polled service = %q, want %q", gotSvc, contracts.ServiceBroker)
	}

	if err := m.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}
