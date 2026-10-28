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
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/domain"
)

// --- fakes ---

type memStore struct {
	accounts    map[string]*domain.TradingAccount // account number -> row
	clients     map[string]domain.BrokerClient
	memberships map[string]uuid.UUID // client id -> tenant user
	statements  []*domain.StatementRecord
	failWith    error
}

func newMemStore() *memStore {
	return &memStore{accounts: map[string]*domain.TradingAccount{}, clients: map[string]domain.BrokerClient{}, memberships: map[string]uuid.UUID{}}
}

func (m *memStore) UpsertClient(_ context.Context, tenantID uuid.UUID, c domain.ClientUpsert, at time.Time) error {
	if m.failWith != nil {
		return m.failWith
	}
	m.clients[c.ClientID] = domain.BrokerClient{TenantID: tenantID, ExternalClientID: c.ClientID, IsPartner: c.IsPartner, ReportedAt: at}
	return nil
}

func (m *memStore) FindAccount(_ context.Context, _ uuid.UUID, number string) (*domain.TradingAccount, error) {
	if m.failWith != nil {
		return nil, m.failWith
	}
	if a, ok := m.accounts[number]; ok {
		cp := *a
		return &cp, nil
	}
	return nil, nil
}

func (m *memStore) CreateAccountIfAbsent(_ context.Context, acc *domain.TradingAccount) (*domain.TradingAccount, error) {
	if existing, ok := m.accounts[acc.AccountNumber]; ok {
		cp := *existing
		return &cp, nil
	}
	cp := *acc
	m.accounts[acc.AccountNumber] = &cp
	out := cp
	return &out, nil
}

func (m *memStore) SaveAccount(_ context.Context, acc *domain.TradingAccount) error {
	cp := *acc
	m.accounts[acc.AccountNumber] = &cp
	return nil
}

func (m *memStore) FindMembershipByClient(_ context.Context, _ uuid.UUID, client string) (*uuid.UUID, error) {
	if id, ok := m.memberships[client]; ok {
		return &id, nil
	}
	return nil, nil
}

func (m *memStore) RecordStatement(_ context.Context, rec *domain.StatementRecord) error {
	m.statements = append(m.statements, rec)
	return nil
}

func (m *memStore) ListPartners(context.Context, uuid.UUID) ([]domain.PartnerView, error) {
	return nil, nil
}

type memPublisher struct {
	events []contracts.RebateEvent
	keys   []string
	err    error
}

func (p *memPublisher) Publish(_ context.Context, topic, key string, payload []byte) error {
	if p.err != nil {
		return p.err
	}
	if topic != contracts.TopicRebateEvents {
		return errors.New("wrong topic " + topic)
	}
	var ev contracts.RebateEvent
	if err := json.Unmarshal(payload, &ev); err != nil {
		return err
	}
	p.events = append(p.events, ev)
	p.keys = append(p.keys, key)
	return nil
}

func (p *memPublisher) Close() error { return nil }

// --- fixtures ---

var (
	exness  = uuid.MustParse("00000000-0000-0000-0000-00000000e001")
	hungTU  = uuid.MustParse("00000000-0000-0000-0000-0000000000a3")
	closeAt = time.Date(2026, 10, 10, 9, 0, 0, 0, time.UTC)
)

func newTestProcessor() (*Processor, *memStore, *memPublisher) {
	store, pub := newMemStore(), &memPublisher{}
	p := NewProcessor(store, pub, nil)
	p.now = func() time.Time { return time.Date(2026, 10, 11, 3, 0, 0, 0, time.UTC) }
	return p, store, pub
}

func trade(ticket, account, amount, currency string) domain.TradeLine {
	return domain.TradeLine{
		Ticket: ticket, AccountNumber: account, Symbol: "xauusd", Lots: decimal.RequireFromString("125"),
		CloseTime: closeAt, RebateAmount: decimal.RequireFromString(amount), RebateCurrency: currency,
	}
}

func account(client, number, currency string) domain.AccountUpsert {
	t := domain.AccountTypeStandard
	if currency == contracts.CurrencyUSC {
		t = domain.AccountTypeCent
	}
	return domain.AccountUpsert{ClientID: client, AccountNumber: number, Platform: "MT5", AccountType: t, Currency: currency, Status: "ACTIVE"}
}

func event(t *testing.T, typ string, data any) domain.WebhookEvent {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	return domain.WebhookEvent{EventID: "evt-" + typ, EventType: typ, OccurredAt: closeAt, Data: raw}
}

func statement(trades []domain.TradeLine, clawbacks []domain.ClawbackLine) *domain.Statement {
	st := &domain.Statement{SchemaVersion: "1.0", StatementDate: "2026-10-22", Trades: trades, Clawbacks: clawbacks}
	st.Totals.TradeCount, st.Totals.ClawbackCount = len(trades), len(clawbacks)
	for _, t := range trades {
		st.Totals.RebateTotalUsd = st.Totals.RebateTotalUsd.Add(domain.ToUsd(t.RebateAmount, t.RebateCurrency))
	}
	for _, c := range clawbacks {
		st.Totals.ClawbackTotalUsd = st.Totals.ClawbackTotalUsd.Add(domain.ToUsd(c.Amount, c.Currency))
	}
	return st
}

// --- webhook ---

func TestWebhookAccountThenTradeOfMember(t *testing.T) {
	p, store, pub := newTestProcessor()
	store.memberships["exn-hung"] = hungTU

	res, err := p.ProcessWebhook(context.Background(), exness, &domain.WebhookEnvelope{SchemaVersion: "1.0", Events: []domain.WebhookEvent{
		event(t, domain.EventAccountUpsert, account("exn-hung", "51234567", "USD")),
		event(t, domain.EventTradeClosed, trade("88812345", "51234567", "1000", "USD")),
	}})
	if err != nil || res.Accepted != 2 || res.Rejected != 0 {
		t.Fatalf("res %+v err %v", res, err)
	}
	ev := pub.events[0]
	if ev.Type != contracts.RebateEventTrade || ev.TenantID != exness || ev.Trade.TenantUserID == nil || *ev.Trade.TenantUserID != hungTU {
		t.Fatalf("event %+v", ev)
	}
	if ev.Trade.Symbol != "XAUUSD" || !ev.Trade.CloseTime.Equal(closeAt) || ev.Trade.TradingAccountID != store.accounts["51234567"].ID {
		t.Fatalf("trade %+v", ev.Trade)
	}
	if pub.keys[0] != exness.String()+":51234567" {
		t.Fatalf("partition key %s", pub.keys[0])
	}
}

func TestTradeOfUnknownAccountIsKeptForF0(t *testing.T) {
	p, store, pub := newTestProcessor()
	if _, err := p.IngestTrades(context.Background(), exness, []domain.TradeLine{trade("T-1", "999", "50", "USC")}); err != nil {
		t.Fatal(err)
	}
	if len(pub.events) != 1 || pub.events[0].Trade.TenantUserID != nil {
		t.Fatal("trade of an account without a member must be published without trader (F0 keeps 100%)")
	}
	acc := store.accounts["999"]
	if acc == nil || acc.Currency != "USC" || acc.AccountType != domain.AccountTypeCent || acc.Platform != nil || acc.ExternalClientID != nil {
		t.Fatalf("placeholder account = %+v", acc)
	}
}

func TestAccountReportedLaterIsClaimedOnNextTrade(t *testing.T) {
	p, store, pub := newTestProcessor()
	ctx := context.Background()
	// Broker reports the account before the client ever logs in to Zentrix.
	if _, err := p.ProcessWebhook(ctx, exness, &domain.WebhookEnvelope{SchemaVersion: "1.0", Events: []domain.WebhookEvent{
		event(t, domain.EventAccountUpsert, account("exn-hung", "51234567", "USD")),
	}}); err != nil {
		t.Fatal(err)
	}
	if store.accounts["51234567"].TenantUserID != nil {
		t.Fatal("no membership yet")
	}

	// The client logs in (auth-svc creates the membership), then trades.
	store.memberships["exn-hung"] = hungTU
	if _, err := p.IngestTrades(ctx, exness, []domain.TradeLine{trade("T-2", "51234567", "10", "USD")}); err != nil {
		t.Fatal(err)
	}
	if got := pub.events[0].Trade.TenantUserID; got == nil || *got != hungTU {
		t.Fatal("trade after login must be attributed to the member")
	}
	if owner := store.accounts["51234567"].TenantUserID; owner == nil || *owner != hungTU {
		t.Fatal("account must be claimed by the member")
	}
}

func TestAccountUpsertRules(t *testing.T) {
	ctx := context.Background()
	p, store, _ := newTestProcessor()
	store.memberships["exn-hung"] = hungTU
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
	if err := p.account(ctx, exness, archived); err != nil || store.accounts["51234567"].Status != "ARCHIVED" {
		t.Fatalf("status update: %v", err)
	}
	bad := account("exn-hung", "1", "USD")
	bad.AccountType = domain.AccountTypeCent
	if err := p.account(ctx, exness, bad); err == nil {
		t.Fatal("CENT account in USD accepted")
	}

	// A placeholder created from a trade gets its owner from ACCOUNT_UPSERT.
	if _, err := p.IngestTrades(ctx, exness, []domain.TradeLine{trade("T-9", "777", "5", "USD")}); err != nil {
		t.Fatal(err)
	}
	if err := p.account(ctx, exness, account("exn-hung", "777", "USD")); err != nil {
		t.Fatal(err)
	}
	if a := store.accounts["777"]; a.ExternalClientID == nil || *a.ExternalClientID != "exn-hung" || a.Platform == nil || *a.Platform != "MT5" {
		t.Fatalf("placeholder not completed: %+v", a)
	}
}

func TestWebhookRejectsPerEventAndEnvelope(t *testing.T) {
	p, _, pub := newTestProcessor()
	ctx := context.Background()

	noClose := trade("T-1", "1", "10", "USD")
	noClose.CloseTime = time.Time{}
	typo := domain.WebhookEvent{EventID: "e-typo", EventType: domain.EventTradeClosed, Data: json.RawMessage(`{"tiket":"T-2"}`)}

	res, err := p.ProcessWebhook(ctx, exness, &domain.WebhookEnvelope{SchemaVersion: "1.0", Events: []domain.WebhookEvent{
		event(t, domain.EventTradeClosed, noClose),
		event(t, domain.EventTradeClosed, trade("T-3", "1", "-5", "USD")),
		event(t, "REBATE_CLAWBACK", domain.ClawbackLine{}),
		typo,
		event(t, domain.EventTradeClosed, trade("T-4", "1", "10", "USD")),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Accepted != 1 || res.Rejected != 4 || len(pub.events) != 1 {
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

	if _, err := p.ProcessWebhook(ctx, exness, &domain.WebhookEnvelope{SchemaVersion: "2.0", Events: []domain.WebhookEvent{typo}}); !errors.Is(err, ErrInvalidEnvelope) {
		t.Fatalf("schema version: %v", err)
	}
	if _, err := p.ProcessWebhook(ctx, exness, &domain.WebhookEnvelope{SchemaVersion: "1.0"}); !errors.Is(err, ErrInvalidEnvelope) {
		t.Fatalf("empty events: %v", err)
	}
}

func TestInfraFailureFailsWholeRequest(t *testing.T) {
	p, store, pub := newTestProcessor()
	pub.err = errors.New("kafka down")
	_, err := p.IngestTrades(context.Background(), exness, []domain.TradeLine{trade("T-1", "1", "10", "USD")})
	if err == nil || !IsInfra(err) {
		t.Fatalf("kafka failure must fail the request for a retry, got %v", err)
	}
	pub.err = nil
	store.failWith = errors.New("db down")
	if _, err := p.IngestTrades(context.Background(), exness, []domain.TradeLine{trade("T-1", "1", "10", "USD")}); !IsInfra(err) {
		t.Fatalf("db failure: %v", err)
	}
}

// --- statement ---

func TestStatementTradesThenClawbacksPerOrder(t *testing.T) {
	p, store, pub := newTestProcessor()
	store.memberships["exn-hung"] = hungTU
	st := statement(
		[]domain.TradeLine{trade("88812345", "51234567", "1000", "USD")},
		[]domain.ClawbackLine{{OriginalTicket: "88812345", AccountNumber: "51234567", Amount: decimal.RequireFromString("200"), Currency: "USD", Reason: "SCALPING"}},
	)
	st.Accounts = []domain.AccountUpsert{account("exn-hung", "51234567", "USD")}

	res, err := p.ProcessStatement(context.Background(), exness, st, domain.StatementSourcePull)
	if err != nil || res.Accepted != 3 || res.Rejected != 0 {
		t.Fatalf("res %+v err %v", res, err)
	}
	if len(pub.events) != 2 || pub.events[0].Type != contracts.RebateEventTrade || pub.events[1].Type != contracts.RebateEventClawback {
		t.Fatal("trade must be published before its clawback")
	}
	cb := pub.events[1].Clawback
	if cb.ClawbackID != "CB-2026-10-22-88812345" || cb.OriginalTicket != "88812345" || cb.StatementDate != "2026-10-22" {
		t.Fatalf("clawback %+v", cb)
	}
	if pub.keys[0] != pub.keys[1] {
		t.Fatal("trade and clawback of one account must share the partition key")
	}
	if rec := store.statements[0]; rec.Status != domain.StatementProcessed || rec.LinesAccepted != 3 || rec.Source != "PULL" {
		t.Fatalf("statement record %+v", rec)
	}
}

func TestStatementTotalsMismatchAppliesNothing(t *testing.T) {
	p, store, pub := newTestProcessor()
	st := statement([]domain.TradeLine{trade("T-1", "1", "10", "USD"), trade("T-2", "1", "5", "USD")}, nil)
	st.Trades = st.Trades[:1] // truncated in transit

	if _, err := p.ProcessStatement(context.Background(), exness, st, domain.StatementSourceUpload); !errors.Is(err, ErrInvalidEnvelope) {
		t.Fatalf("got %v", err)
	}
	if len(pub.events) != 0 {
		t.Fatal("nothing from a mismatching statement may be applied")
	}
	if rec := store.statements[0]; rec.Status != domain.StatementFailed || rec.Error == nil {
		t.Fatalf("record %+v", rec)
	}
}

func TestStatementPartialAndUnknownClawbackAccount(t *testing.T) {
	p, store, _ := newTestProcessor()
	st := statement(nil, []domain.ClawbackLine{{OriginalTicket: "X", AccountNumber: "never-seen", Amount: decimal.NewFromInt(1), Currency: "USD", Reason: "OTHER"}})
	res, err := p.ProcessStatement(context.Background(), exness, st, domain.StatementSourceUpload)
	if err != nil || res.Rejected != 1 {
		t.Fatalf("res %+v err %v", res, err)
	}
	if !strings.Contains(res.Errors[0].Reason, "unknown") || store.statements[0].Status != domain.StatementPartial {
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
		st := statement([]domain.TradeLine{trade("T-"+date, "1", "10", "USD")}, nil)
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
	if len(calls) != 1 || calls[0] != "2026-10-22" || len(pub.events) != 1 {
		t.Fatalf("calls %v, events %d", calls, len(pub.events))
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
	if len(store.statements) != 1 || store.statements[0].Status != domain.StatementFailed {
		t.Fatal("failed pull must be recorded")
	}
	fail = false
	puller.RunOnce(context.Background())
	if len(store.statements) != 2 || store.statements[1].Status != domain.StatementProcessed {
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
