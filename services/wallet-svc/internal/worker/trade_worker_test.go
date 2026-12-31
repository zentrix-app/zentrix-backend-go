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

func (r *recordingAffiliate) SplitWaiting(context.Context, uuid.UUID) (*entity.Transaction, error) {
	return nil, r.err
}

type fakeFailures struct {
	refs      []string
	recalls   int
	err       error
	recallErr error
}

func (f *fakeFailures) Record(_ context.Context, ev *contracts.RebateEvent, _ []byte, _ error) error {
	f.refs = append(f.refs, string(ev.Type))
	return f.err
}

func (f *fakeFailures) ApplyRecalls(context.Context, uuid.UUID, string) error {
	f.recalls++
	return f.recallErr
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
	w := NewTradeIngestionWorker(nil, rec, &fakeFailures{}, nil)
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
	if err := NewTradeIngestionWorker(nil, rec, &fakeFailures{}, nil).Handle(context.Background(), "k", raw); err != nil {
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
	noTicket := []byte(`{"schema_version":1,"type":"TRADE","tenant_id":"` + uuid.NewString() + `"}`)
	trade := encode(t, contracts.RebateEvent{
		SchemaVersion: contracts.CurrentSchemaVersion, Type: contracts.RebateEventTrade, TenantID: uuid.New(),
		Trade: &contracts.TradeClosed{TradingAccountID: uuid.New(), AccountNumber: "1", Ticket: "1", Lots: decimal.NewFromInt(1),
			CloseTime: time.Now(), RebateAmount: decimal.NewFromInt(1), RebateCurrency: "USD"},
	})
	recordErr := errors.New("database down")
	cases := []struct {
		name       string
		payload    []byte
		svcErr     error
		failures   fakeFailures
		wantErr    error // the event is retried
		wantRecord bool
	}{
		{"malformed json is dropped", []byte("{"), nil, fakeFailures{}, nil, false},
		{"event without a tenant is dropped", []byte(`{"schema_version":1,"type":"TRADE"}`), nil, fakeFailures{}, nil, false},
		{"invalid event of a tenant is recorded", noTicket, nil, fakeFailures{}, nil, true},
		{"permanent rejection is recorded", valid, service.ErrClawbackExceedsOriginal, fakeFailures{}, nil, true},
		{"rejection that cannot be recorded is retried", valid, service.ErrClawbackExceedsOriginal, fakeFailures{err: recordErr}, recordErr, true},
		{"recall of a missing trade is recorded", valid, service.ErrOriginalTradeNotFound, fakeFailures{}, nil, true},
		{"trade whose recalls cannot be applied is retried", trade, nil, fakeFailures{recallErr: recordErr}, recordErr, false},
		{"recall of a waiting trade is recorded", valid, service.ErrOriginalTradePending, fakeFailures{}, nil, true},
		{"database failure is retried", valid, recordErr, fakeFailures{}, recordErr, false},
	}
	for _, tc := range cases {
		err := NewTradeIngestionWorker(nil, &recordingAffiliate{err: tc.svcErr}, &tc.failures, nil).Handle(context.Background(), "k", tc.payload)
		if !errors.Is(err, tc.wantErr) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.wantErr)
		}
		if recorded := len(tc.failures.refs) > 0; recorded != tc.wantRecord {
			t.Errorf("%s: recorded = %v, want %v", tc.name, recorded, tc.wantRecord)
		}
	}
}

func TestTradeIngestionWorker_StartAndStop(t *testing.T) {
	bus := messaging.NewMemoryBus()
	rec := &recordingAffiliate{}
	w := NewTradeIngestionWorker(bus, rec, &fakeFailures{}, nil)

	w.Stop()

	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	w.Stop()
}
