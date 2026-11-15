package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/testutil"
)

// --- fixtures ---

var (
	exness  = uuid.MustParse("00000000-0000-0000-0000-00000000e001")
	hungTU  = uuid.MustParse("00000000-0000-0000-0000-0000000000a3")
	closeAt = time.Date(2026, 10, 10, 9, 0, 0, 0, time.UTC)
)

func newTestProcessor() (*Processor, *testutil.MockStore, *testutil.MockPublisher) {
	store := testutil.NewMockStore()
	pub := testutil.NewMockPublisher()
	p := NewProcessor(store, pub, nil)
	p.now = func() time.Time { return time.Date(2026, 10, 11, 3, 0, 0, 0, time.UTC) }
	return p, store, pub
}

func trade(ticket, account, amount, currency string) entity.TradeLine {
	return entity.TradeLine{
		Ticket: ticket, AccountNumber: account, Symbol: "xauusd", Lots: decimal.RequireFromString("125"),
		CloseTime: closeAt, RebateAmount: decimal.RequireFromString(amount), RebateCurrency: currency,
	}
}

func account(client, number, currency string) entity.AccountUpsert {
	t := entity.AccountTypeStandard
	if currency == contracts.CurrencyUSC {
		t = entity.AccountTypeCent
	}
	return entity.AccountUpsert{ClientID: client, AccountNumber: number, Platform: "MT5", AccountType: t, Currency: currency, Status: "ACTIVE"}
}

func event(t *testing.T, typ string, data any) entity.WebhookEvent {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	return entity.WebhookEvent{EventID: "evt-" + typ, EventType: typ, OccurredAt: closeAt, Data: raw}
}

func statement(trades []entity.TradeLine, clawbacks []entity.ClawbackLine) *entity.Statement {
	st := &entity.Statement{SchemaVersion: "1.0", StatementDate: "2026-10-22", Trades: trades, Clawbacks: clawbacks}
	st.Totals.TradeCount, st.Totals.ClawbackCount = len(trades), len(clawbacks)
	for _, t := range trades {
		st.Totals.RebateTotalUsd = st.Totals.RebateTotalUsd.Add(entity.ToUsd(t.RebateAmount, t.RebateCurrency))
	}
	for _, c := range clawbacks {
		st.Totals.ClawbackTotalUsd = st.Totals.ClawbackTotalUsd.Add(entity.ToUsd(c.Amount, c.Currency))
	}
	return st
}

// --- webhook ---

func TestWebhookAccountThenTradeOfMember(t *testing.T) {
	p, store, pub := newTestProcessor()
	store.SetMembership(exness, "exn-hung", hungTU)

	res, err := p.ProcessWebhook(context.Background(), exness, &entity.WebhookEnvelope{SchemaVersion: "1.0", Events: []entity.WebhookEvent{
		event(t, entity.EventAccountUpsert, account("exn-hung", "51234567", "USD")),
		event(t, entity.EventTradeClosed, trade("88812345", "51234567", "1000", "USD")),
	}})
	if err != nil || res.Accepted != 2 || res.Rejected != 0 {
		t.Fatalf("res %+v err %v", res, err)
	}
	ev := pub.Events[0]
	if ev.Type != contracts.RebateEventTrade || ev.TenantID != exness || ev.Trade.TenantUserID == nil || *ev.Trade.TenantUserID != hungTU {
		t.Fatalf("event %+v", ev)
	}
	if ev.Trade.Symbol != "XAUUSD" || !ev.Trade.CloseTime.Equal(closeAt) || ev.Trade.TradingAccountID != store.Account(exness, "51234567").ID {
		t.Fatalf("trade %+v", ev.Trade)
	}
	if pub.Keys[0] != exness.String()+":51234567" {
		t.Fatalf("partition key %s", pub.Keys[0])
	}
}

func TestTradeOfUnknownAccountIsKeptForF0(t *testing.T) {
	p, store, pub := newTestProcessor()
	if _, err := p.IngestTrades(context.Background(), exness, []entity.TradeLine{trade("T-1", "999", "50", "USC")}); err != nil {
		t.Fatal(err)
	}
	if len(pub.Events) != 1 || pub.Events[0].Trade.TenantUserID != nil {
		t.Fatal("trade of an account without a member must be published without trader (F0 keeps 100%)")
	}
	acc := store.Account(exness, "999")
	if acc == nil || acc.Currency != "USC" || acc.AccountType != entity.AccountTypeCent || acc.Platform != nil || acc.ExternalClientID != nil {
		t.Fatalf("placeholder account = %+v", acc)
	}
}

func TestAccountReportedLaterIsClaimedOnNextTrade(t *testing.T) {
	p, store, pub := newTestProcessor()
	ctx := context.Background()
	// Broker reports the account before the client ever logs in to Zentrix.
	if _, err := p.ProcessWebhook(ctx, exness, &entity.WebhookEnvelope{SchemaVersion: "1.0", Events: []entity.WebhookEvent{
		event(t, entity.EventAccountUpsert, account("exn-hung", "51234567", "USD")),
	}}); err != nil {
		t.Fatal(err)
	}
	if store.Account(exness, "51234567").TenantUserID != nil {
		t.Fatal("no membership yet")
	}

	// The client logs in (auth-svc creates the membership), then trades.
	store.SetMembership(exness, "exn-hung", hungTU)
	if _, err := p.IngestTrades(ctx, exness, []entity.TradeLine{trade("T-2", "51234567", "10", "USD")}); err != nil {
		t.Fatal(err)
	}
	if got := pub.Events[0].Trade.TenantUserID; got == nil || *got != hungTU {
		t.Fatal("trade after login must be attributed to the member")
	}
	if owner := store.Account(exness, "51234567").TenantUserID; owner == nil || *owner != hungTU {
		t.Fatal("account must be claimed by the member")
	}
}

func TestAccountUpsertRules(t *testing.T) {
	ctx := context.Background()
	p, store, _ := newTestProcessor()
	store.SetMembership(exness, "exn-hung", hungTU)
	if err := p.account(ctx, exness, account("exn-hung", "51234567", "USD")); err != nil {
		t.Fatal(err)
	}

	if err := p.account(ctx, exness, account("exn-lan", "51234567", "USD")); !errors.Is(err, ErrAccountOwnerConflict) {
		t.Fatalf("moving an account to another client: %v", err)
	}
	if err := p.account(ctx, exness, account("exn-hung", "51234567", "USC")); !errors.Is(err, ErrAccountTypeChange) {
		t.Fatalf("changing account currency: %v", err)
	}
	archived := account("exn-hung", "51234567", "USD")
	archived.Status = "ARCHIVED"
	if err := p.account(ctx, exness, archived); err != nil || store.Account(exness, "51234567").Status != "ARCHIVED" {
		t.Fatalf("status update: %v", err)
	}
	bad := account("exn-hung", "1", "USD")
	bad.AccountType = entity.AccountTypeCent
	if err := p.account(ctx, exness, bad); err == nil {
		t.Fatal("CENT account in USD accepted")
	}

	// A placeholder created from a trade gets its owner from ACCOUNT_UPSERT.
	if _, err := p.IngestTrades(ctx, exness, []entity.TradeLine{trade("T-9", "777", "5", "USD")}); err != nil {
		t.Fatal(err)
	}
	if err := p.account(ctx, exness, account("exn-hung", "777", "USD")); err != nil {
		t.Fatal(err)
	}
	if a := store.Account(exness, "777"); a.ExternalClientID == nil || *a.ExternalClientID != "exn-hung" || a.Platform == nil || *a.Platform != "MT5" {
		t.Fatalf("placeholder not completed: %+v", a)
	}

}

func TestWebhookRejectsPerEventAndEnvelope(t *testing.T) {
	p, _, pub := newTestProcessor()
	ctx := context.Background()

	noClose := trade("T-1", "1", "10", "USD")
	noClose.CloseTime = time.Time{}
	typo := entity.WebhookEvent{EventID: "e-typo", EventType: entity.EventTradeClosed, Data: json.RawMessage(`{"tiket":"T-2"}`)}

	res, err := p.ProcessWebhook(ctx, exness, &entity.WebhookEnvelope{SchemaVersion: "1.0", Events: []entity.WebhookEvent{
		event(t, entity.EventTradeClosed, noClose),
		event(t, entity.EventTradeClosed, trade("T-3", "1", "-5", "USD")),
		event(t, "REBATE_CLAWBACK", entity.ClawbackLine{}),
		typo,
		event(t, entity.EventTradeClosed, trade("T-4", "1", "10", "USD")),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Accepted != 1 || res.Rejected != 4 || len(pub.Events) != 1 {
		t.Fatalf("res %+v", res)
	}
	reasons := ""
	for _, e := range res.Errors {
		reasons += e.Reason + "|"
	}
	for _, want := range []string{"close_time is required", "must not be negative", "unsupported event_type", "unknown field"} {
		if !strings.Contains(reasons, want) {
			t.Errorf("missing rejection %q in %s", want, reasons)
		}
	}

	if _, err := p.ProcessWebhook(ctx, exness, &entity.WebhookEnvelope{SchemaVersion: "2.0", Events: []entity.WebhookEvent{typo}}); !errors.Is(err, ErrInvalidEnvelope) {
		t.Fatalf("schema version: %v", err)
	}
	if _, err := p.ProcessWebhook(ctx, exness, &entity.WebhookEnvelope{SchemaVersion: "1.0"}); !errors.Is(err, ErrInvalidEnvelope) {
		t.Fatalf("empty events: %v", err)
	}
}

func TestInfraFailureFailsWholeRequest(t *testing.T) {
	p, store, pub := newTestProcessor()
	pub.Err = errors.New("kafka down")
	_, err := p.IngestTrades(context.Background(), exness, []entity.TradeLine{trade("T-1", "1", "10", "USD")})
	if err == nil || !isInfra(err) {
		t.Fatalf("kafka failure must fail the request for a retry, got %v", err)
	}
	pub.Err = nil
	store.FailWith = errors.New("db down")
	if _, err := p.IngestTrades(context.Background(), exness, []entity.TradeLine{trade("T-1", "1", "10", "USD")}); !isInfra(err) {
		t.Fatalf("db failure: %v", err)
	}
}

// --- statement ---

func TestStatementTradesThenClawbacksPerOrder(t *testing.T) {
	p, store, pub := newTestProcessor()
	store.SetMembership(exness, "exn-hung", hungTU)
	st := statement(
		[]entity.TradeLine{trade("88812345", "51234567", "1000", "USD")},
		[]entity.ClawbackLine{{OriginalTicket: "88812345", AccountNumber: "51234567", Amount: decimal.RequireFromString("200"), Currency: "USD", Reason: "SCALPING"}},
	)
	st.Accounts = []entity.AccountUpsert{account("exn-hung", "51234567", "USD")}

	res, err := p.ProcessStatement(context.Background(), exness, st, entity.StatementSourcePull)
	if err != nil || res.Accepted != 3 || res.Rejected != 0 {
		t.Fatalf("res %+v err %v", res, err)
	}
	if len(pub.Events) != 2 || pub.Events[0].Type != contracts.RebateEventTrade || pub.Events[1].Type != contracts.RebateEventClawback {
		t.Fatal("trade must be published before its clawback")
	}
	cb := pub.Events[1].Clawback
	if cb.ClawbackID != "CB-2026-10-22-88812345" || cb.OriginalTicket != "88812345" || cb.StatementDate != "2026-10-22" {
		t.Fatalf("clawback %+v", cb)
	}
	if pub.Keys[0] != pub.Keys[1] {
		t.Fatal("trade and clawback of one account must share the partition key")
	}
	if rec := store.Statements()[0]; rec.Status != entity.StatementProcessed || rec.LinesAccepted != 3 || rec.Source != "PULL" {
		t.Fatalf("statement record %+v", rec)
	}
}

func TestStatementTotalsMismatchAppliesNothing(t *testing.T) {
	p, store, pub := newTestProcessor()
	st := statement([]entity.TradeLine{trade("T-1", "1", "10", "USD"), trade("T-2", "1", "5", "USD")}, nil)
	st.Trades = st.Trades[:1] // truncated in transit

	if _, err := p.ProcessStatement(context.Background(), exness, st, entity.StatementSourceUpload); !errors.Is(err, ErrInvalidEnvelope) {
		t.Fatalf("got %v", err)
	}
	if len(pub.Events) != 0 {
		t.Fatal("nothing from a mismatching statement may be applied")
	}
	if rec := store.Statements()[0]; rec.Status != entity.StatementFailed || rec.Error == nil {
		t.Fatalf("record %+v", rec)
	}
}

func TestStatementPartialAndUnknownClawbackAccount(t *testing.T) {
	p, store, _ := newTestProcessor()
	st := statement(nil, []entity.ClawbackLine{{OriginalTicket: "X", AccountNumber: "never-seen", Amount: decimal.NewFromInt(1), Currency: "USD", Reason: "OTHER"}})
	res, err := p.ProcessStatement(context.Background(), exness, st, entity.StatementSourceUpload)
	if err != nil || res.Rejected != 1 {
		t.Fatalf("res %+v err %v", res, err)
	}
	if !strings.Contains(res.Errors[0].Reason, "unknown") || store.Statements()[0].Status != entity.StatementPartial {
		t.Fatalf("res %+v", res)
	}
}

// --- pull ---

func TestPullerFetchesYesterdayOnceAfterHour(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		date := r.URL.Query().Get("date")
		calls = append(calls, date)
		st := statement([]entity.TradeLine{trade("T-"+date, "1", "10", "USD")}, nil)
		st.StatementDate = date
		_ = json.NewEncoder(w).Encode(st)
	}))
	defer srv.Close()

	p, _, pub := newTestProcessor()
	now := time.Date(2026, 10, 23, 1, 0, 0, 0, time.UTC)
	puller := &StatementPuller{
		Sources:     map[string]StatementSource{"exness": {Code: "exness", TenantID: exness, URL: srv.URL, Token: "tok"}},
		Fetcher:     HTTPFetcher{Client: srv.Client()},
		Processor:   p,
		PullHourUTC: 2,
		now:         func() time.Time { return now },
	}

	puller.RunOnce(context.Background())
	if len(calls) != 0 {
		t.Fatal("must not pull before the configured hour")
	}
	now = now.Add(2 * time.Hour)
	puller.RunOnce(context.Background())
	puller.RunOnce(context.Background())
	if len(calls) != 1 || calls[0] != "2026-10-22" || len(pub.Events) != 1 {
		t.Fatalf("calls %v, events %d", calls, len(pub.Events))
	}

	// Manual re-pull of any day is allowed.
	if _, err := puller.PullNow(context.Background(), "exness", "2026-10-20"); err != nil {
		t.Fatal(err)
	}
	if _, err := puller.PullNow(context.Background(), "xm", "2026-10-20"); !errors.Is(err, ErrUnknownSource) {
		t.Fatalf("unknown source: %v", err)
	}
}

func TestPullerRetriesAfterFailure(t *testing.T) {
	fail := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		st := statement(nil, nil)
		st.StatementDate = r.URL.Query().Get("date")
		_ = json.NewEncoder(w).Encode(st)
	}))
	defer srv.Close()

	p, store, _ := newTestProcessor()
	puller := &StatementPuller{
		Sources:   map[string]StatementSource{"exness": {Code: "exness", TenantID: exness, URL: srv.URL, Token: "tok"}},
		Fetcher:   HTTPFetcher{Client: srv.Client()},
		Processor: p,
		now:       func() time.Time { return time.Date(2026, 10, 23, 5, 0, 0, 0, time.UTC) },
	}
	puller.RunOnce(context.Background())
	if len(store.Statements()) != 1 || store.Statements()[0].Status != entity.StatementFailed {
		t.Fatal("failed pull must be recorded")
	}
	fail = false
	puller.RunOnce(context.Background())
	if len(store.Statements()) != 2 || store.Statements()[1].Status != entity.StatementProcessed {
		t.Fatal("next tick must retry and succeed")
	}
}

func TestFetcherRejectsWrongDate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st := statement(nil, nil)
		st.StatementDate = "2026-01-01"
		_ = json.NewEncoder(w).Encode(st)
	}))
	defer srv.Close()
	_, err := HTTPFetcher{Client: srv.Client()}.Fetch(context.Background(), StatementSource{URL: srv.URL}, "2026-10-22")
	if err == nil || !strings.Contains(err.Error(), "statement_date") {
		t.Fatalf("got %v", err)
	}
}

type mockOutboxRepo struct {
	database.OutboxRepository
	saved []*database.OutboxMessage
}

func (m *mockOutboxRepo) Save(_ context.Context, _ database.DBTX, msg *database.OutboxMessage) error {
	m.saved = append(m.saved, msg)
	return nil
}

func (m *mockOutboxRepo) SaveBatch(_ context.Context, _ database.DBTX, msgs []*database.OutboxMessage) error {
	m.saved = append(m.saved, msgs...)
	return nil
}

func TestProcessor_WithOutbox_StatementBatch(t *testing.T) {
	store := testutil.NewMockStore()
	pub := testutil.NewMockPublisher()
	outbox := &mockOutboxRepo{}

	p := NewProcessor(store, pub, nil, WithOutbox(outbox))
	p.now = func() time.Time { return time.Date(2026, 10, 11, 3, 0, 0, 0, time.UTC) }

	trades := []entity.TradeLine{
		trade("T-1", "1001", "50", "USD"),
		trade("T-2", "1002", "100", "USD"),
	}
	st := statement(trades, nil)

	res, err := p.ProcessStatement(context.Background(), exness, st, "upload")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Accepted != 2 || res.Rejected != 0 {
		t.Fatalf("expected 2 accepted, got %d accepted, %d rejected", res.Accepted, res.Rejected)
	}

	// Verify that trades were saved to outbox instead of being published directly to RAM
	if len(outbox.saved) != 2 {
		t.Fatalf("expected 2 outbox messages saved, got %d", len(outbox.saved))
	}
	for i, m := range outbox.saved {
		if m.Service != contracts.ServiceBroker {
			t.Errorf("msg %d expected service %s, got %s", i, contracts.ServiceBroker, m.Service)
		}
		if m.Topic != contracts.TopicRebateEvents {
			t.Errorf("msg %d expected topic %s, got %s", i, contracts.TopicRebateEvents, m.Topic)
		}
		if m.Status != database.OutboxStatusPending {
			t.Errorf("msg %d expected status PENDING, got %s", i, m.Status)
		}
	}
	// Direct publisher should NOT receive events when outbox is active
	if len(pub.Events) != 0 {
		t.Fatalf("expected 0 direct publisher events when outbox active, got %d", len(pub.Events))
	}
}

func TestProcessor_WithOutbox_Webhook(t *testing.T) {
	store := testutil.NewMockStore()
	pub := testutil.NewMockPublisher()
	outbox := &mockOutboxRepo{}

	p := NewProcessor(store, pub, nil, WithOutbox(outbox))
	p.now = func() time.Time { return time.Date(2026, 10, 11, 3, 0, 0, 0, time.UTC) }

	res, err := p.ProcessWebhook(context.Background(), exness, &entity.WebhookEnvelope{
		SchemaVersion: "1.0",
		Events: []entity.WebhookEvent{
			event(t, entity.EventAccountUpsert, account("c-1", "9001", "USD")),
			event(t, entity.EventTradeClosed, trade("T-WH-1", "9001", "25", "USD")),
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Accepted != 2 || res.Rejected != 0 {
		t.Fatalf("expected 2 accepted, got %d", res.Accepted)
	}

	if len(outbox.saved) != 1 {
		t.Fatalf("expected 1 outbox message saved from webhook trade, got %d", len(outbox.saved))
	}
	if outbox.saved[0].Service != contracts.ServiceBroker {
		t.Errorf("expected service %s, got %s", contracts.ServiceBroker, outbox.saved[0].Service)
	}
}
