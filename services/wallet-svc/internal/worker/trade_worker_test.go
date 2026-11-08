package worker

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

type recordingAffiliate struct {
	trades    []service.IngestTradeCommand
	clawbacks []service.IngestClawbackCommand
	err       error
}

func (r *recordingAffiliate) ProcessTrade(_ context.Context, cmd service.IngestTradeCommand) (*entity.Transaction, []*entity.CommissionTransaction, error) {
	r.trades = append(r.trades, cmd)
	return nil, nil, r.err
}

func (r *recordingAffiliate) ProcessClawback(_ context.Context, cmd service.IngestClawbackCommand) (*entity.Transaction, []*entity.CommissionTransaction, error) {
	r.clawbacks = append(r.clawbacks, cmd)
	return nil, nil, r.err
}

func encode(t *testing.T, ev contracts.RebateEvent) []byte {
	t.Helper()
	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestHandleDecodesEveryTradeField(t *testing.T) {
	tenant, trader, account := uuid.New(), uuid.New(), uuid.New()
	closeTime := time.Date(2026, 10, 10, 9, 0, 0, 0, time.UTC)
	raw := encode(t, contracts.RebateEvent{
		SchemaVersion: contracts.CurrentSchemaVersion, Type: contracts.RebateEventTrade, TenantID: tenant,
		Trade: &contracts.TradeClosed{
			TenantUserID: &trader, TradingAccountID: account, AccountNumber: "51234567", Ticket: "88812345",
			Symbol: "XAUUSD", Lots: decimal.RequireFromString("125"), CloseTime: closeTime,
			RebateAmount: decimal.RequireFromString("1000"), RebateCurrency: "USD",
		},
	})

	rec := &recordingAffiliate{}
	w := NewTradeIngestionWorker(nil, rec, nil)
	if err := w.Handle(context.Background(), "k", raw); err != nil {
		t.Fatal(err)
	}
	got := rec.trades[0]
	if got.TenantID != tenant || got.TenantUserID == nil || *got.TenantUserID != trader || got.TradingAccountID != account ||
		got.ExternalTransactionID != "88812345" || !got.CloseTime.Equal(closeTime) || !got.RebateAmount.Equal(decimal.RequireFromString("1000")) {
		t.Fatalf("decoded command lost data: %+v", got)
	}
}

func TestHandleClawback(t *testing.T) {
	raw := encode(t, contracts.RebateEvent{
		SchemaVersion: contracts.CurrentSchemaVersion, Type: contracts.RebateEventClawback, TenantID: uuid.New(),
		Clawback: &contracts.RebateClawback{ClawbackID: "CB-1", OriginalTicket: "88812345", AccountNumber: "51234567",
			Amount: decimal.RequireFromString("200"), Currency: "USD"},
	})
	rec := &recordingAffiliate{}
	if err := NewTradeIngestionWorker(nil, rec, nil).Handle(context.Background(), "k", raw); err != nil {
		t.Fatal(err)
	}
	if c := rec.clawbacks[0]; c.OriginalExternalTransactionID != "88812345" || c.ExternalTransactionID != "CB-1" {
		t.Fatalf("clawback = %+v", c)
	}
}

func TestHandleRetryPolicy(t *testing.T) {
	valid := encode(t, contracts.RebateEvent{
		SchemaVersion: contracts.CurrentSchemaVersion, Type: contracts.RebateEventClawback, TenantID: uuid.New(),
		Clawback: &contracts.RebateClawback{ClawbackID: "CB-1", OriginalTicket: "1", AccountNumber: "1", Amount: decimal.NewFromInt(1), Currency: "USD"},
	})
	cases := []struct {
		name      string
		payload   []byte
		svcErr    error
		wantRetry bool
	}{
		{"malformed json is dropped", []byte("{"), nil, false},
		{"invalid event is dropped", []byte(`{"schema_version":1,"type":"TRADE"}`), nil, false},
		{"permanent rejection is dropped", valid, service.ErrClawbackExceedsOriginal, false},
		{"original trade not there yet is retried", valid, service.ErrOriginalTradeNotFound, true},
		{"no F0 yet is retried", valid, service.ErrF0NotFound, true},
	}
	for _, tc := range cases {
		err := NewTradeIngestionWorker(nil, &recordingAffiliate{err: tc.svcErr}, nil).Handle(context.Background(), "k", tc.payload)
		if (err != nil) != tc.wantRetry {
			t.Errorf("%s: err = %v, want retry %v", tc.name, err, tc.wantRetry)
		}
		if tc.wantRetry && !errors.Is(err, tc.svcErr) {
			t.Errorf("%s: wrong error %v", tc.name, err)
		}
	}
}

func TestTradeIngestionWorker_StartAndStop(t *testing.T) {
	bus := messaging.NewMemoryBus()
	rec := &recordingAffiliate{}
	w := NewTradeIngestionWorker(bus, rec, nil)

	w.Stop()

	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	w.Stop()
}
