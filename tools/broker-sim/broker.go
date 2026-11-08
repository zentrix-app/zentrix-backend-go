package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts/brokerv1"
)

// Broker is the simulated broker back office: it keeps clients, accounts and
// trades, pushes signed webhooks to Zentrix and serves daily statements.
type Broker struct {
	state          *State
	webhookURL     string
	webhookSecret  []byte
	statementToken string
	http           *http.Client
	now            func() time.Time
}

func (b *Broker) Register(mux *http.ServeMux) {
	// Pull direction: Zentrix fetches the daily statement.
	mux.HandleFunc("GET /statements", b.statement)
	mux.HandleFunc("GET /health", b.health)

	// Simulator controls (local only, no auth).
	mux.HandleFunc("GET /sim/state", b.getState)
	mux.HandleFunc("POST /sim/seed", b.seed)
	mux.HandleFunc("POST /sim/clients", b.createClient)
	mux.HandleFunc("POST /sim/accounts", b.createAccount)
	mux.HandleFunc("POST /sim/trades", b.createTrades)
	mux.HandleFunc("POST /sim/clawbacks", b.createClawback)
	mux.HandleFunc("POST /sim/push-all", b.pushAll)
}

// --- push ---

// PushResult is what Zentrix answered to one webhook.
type PushResult struct {
	Status   int             `json:"status"`
	Response json.RawMessage `json:"response,omitempty"`
	Error    string          `json:"error,omitempty"`
}

// push signs and sends events as one webhook.
func (b *Broker) push(ctx context.Context, events []brokerv1.WebhookEvent) PushResult {
	body, err := json.Marshal(brokerv1.WebhookEnvelope{SchemaVersion: brokerv1.SchemaVersion, Events: events})
	if err != nil {
		return PushResult{Error: err.Error()}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.webhookURL, bytes.NewReader(body))
	if err != nil {
		return PushResult{Error: err.Error()}
	}
	ts, sig := brokerv1.SignNow(b.webhookSecret, body, b.now())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(brokerv1.HeaderTimestamp, ts)
	req.Header.Set(brokerv1.HeaderSignature, sig)

	resp, err := b.http.Do(req)
	if err != nil {
		return PushResult{Error: "zentrix unreachable: " + err.Error()}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	res := PushResult{Status: resp.StatusCode}
	if json.Valid(raw) {
		res.Response = raw
	} else {
		res.Error = string(raw)
	}
	return res
}

func (b *Broker) event(eventType string, data any) brokerv1.WebhookEvent {
	raw, _ := json.Marshal(data)
	return brokerv1.WebhookEvent{EventID: "sim-" + randomID(9), EventType: eventType, OccurredAt: b.now().UTC(), Data: raw}
}

// --- controls ---

type clientRequest struct {
	ClientID      string `json:"client_id"`
	Email         string `json:"email"`
	EmailVerified *bool  `json:"email_verified"`
	Name          string `json:"name"`
	IsPartner     bool   `json:"is_partner"`
	PartnerCode   string `json:"partner_code"`
	// OpenAccount opens a trading account right away (USD or USC).
	OpenAccount string `json:"open_account"`
	Push        *bool  `json:"push"`
}

func (b *Broker) createClient(w http.ResponseWriter, r *http.Request) {
	var req clientRequest
	if !decode(w, r, &req) {
		return
	}
	res, err := b.addClient(r.Context(), req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (b *Broker) addClient(ctx context.Context, req clientRequest) (map[string]any, error) {
	if req.Email == "" {
		return nil, fmt.Errorf("email is required")
	}
	if req.ClientID == "" {
		req.ClientID = "sim-" + strings.ToLower(randomID(6))
	}
	if req.Name == "" {
		req.Name = req.Email
	}
	verified := req.EmailVerified == nil || *req.EmailVerified
	client, err := b.state.UpsertClient(Client{
		ClientID: req.ClientID, Email: strings.ToLower(req.Email), EmailVerified: verified,
		Name: req.Name, IsPartner: req.IsPartner, PartnerCode: req.PartnerCode,
	})
	if err != nil {
		return nil, err
	}

	events := []brokerv1.WebhookEvent{b.event(brokerv1.EventClientUpsert, client.upsert())}
	out := map[string]any{"client": client}
	if req.OpenAccount != "" {
		acc, err := b.state.OpenAccount(client.ClientID, brokerv1.PlatformMT5, strings.ToUpper(req.OpenAccount))
		if err != nil {
			return nil, err
		}
		events = append(events, b.event(brokerv1.EventAccountUpsert, acc))
		out["account"] = acc
	}
	if req.Push == nil || *req.Push {
		out["webhook"] = b.push(ctx, events)
	}
	return out, nil
}

type accountRequest struct {
	ClientID string `json:"client_id"`
	Platform string `json:"platform"`
	Currency string `json:"currency"`
	Push     *bool  `json:"push"`
}

func (b *Broker) createAccount(w http.ResponseWriter, r *http.Request) {
	var req accountRequest
	if !decode(w, r, &req) {
		return
	}
	if req.Platform == "" {
		req.Platform = brokerv1.PlatformMT5
	}
	if req.Currency == "" {
		req.Currency = "USD"
	}
	acc, err := b.state.OpenAccount(req.ClientID, strings.ToUpper(req.Platform), strings.ToUpper(req.Currency))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	out := map[string]any{"account": acc}
	if req.Push == nil || *req.Push {
		out["webhook"] = b.push(r.Context(), []brokerv1.WebhookEvent{b.event(brokerv1.EventAccountUpsert, acc)})
	}
	writeJSON(w, http.StatusOK, out)
}

type tradesRequest struct {
	AccountNumber string `json:"account_number"`
	Count         int    `json:"count"`
	// Lots per trade; random 0.01..5.00 when empty.
	Lots string `json:"lots"`
	// RebatePerLot in USD (default 8, as in the spec); a cent account gets x100 USC.
	RebatePerLot string `json:"rebate_per_lot"`
	// CloseTime of every generated trade (RFC3339); default now. Use a past
	// day to build that day's statement.
	CloseTime string `json:"close_time"`
	Symbol    string `json:"symbol"`
	// DropWebhook stores the trades but does not push them: the next daily
	// statement must make up for it.
	DropWebhook bool `json:"drop_webhook"`
}

func (b *Broker) createTrades(w http.ResponseWriter, r *http.Request) {
	var req tradesRequest
	if !decode(w, r, &req) {
		return
	}
	trades, err := b.generateTrades(req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	out := map[string]any{"trades": trades}
	if !req.DropWebhook {
		events := make([]brokerv1.WebhookEvent, 0, len(trades))
		for _, t := range trades {
			events = append(events, b.event(brokerv1.EventTradeClosed, t.TradeLine))
		}
		res := b.push(r.Context(), events)
		if res.Status == http.StatusOK {
			for _, t := range trades {
				_ = b.state.MarkDelivered(t.Ticket)
			}
		}
		out["webhook"] = res
	}
	writeJSON(w, http.StatusOK, out)
}

func (b *Broker) generateTrades(req tradesRequest) ([]*Trade, error) {
	acc, ok := b.state.Account(req.AccountNumber)
	if !ok {
		return nil, fmt.Errorf("unknown account %q", req.AccountNumber)
	}
	if req.Count <= 0 {
		req.Count = 1
	}
	if req.Count > brokerv1.MaxWebhookEvents {
		return nil, fmt.Errorf("count must be at most %d", brokerv1.MaxWebhookEvents)
	}
	perLot := decimal.NewFromInt(8)
	if req.RebatePerLot != "" {
		v, err := decimal.NewFromString(req.RebatePerLot)
		if err != nil {
			return nil, fmt.Errorf("invalid rebate_per_lot")
		}
		perLot = v
	}
	if acc.Currency == "USC" {
		perLot = perLot.Mul(decimal.NewFromInt(100))
	}
	closeTime := b.now().UTC()
	if req.CloseTime != "" {
		t, err := time.Parse(time.RFC3339, req.CloseTime)
		if err != nil {
			return nil, fmt.Errorf("close_time must be RFC3339")
		}
		closeTime = t.UTC()
	}
	symbol := req.Symbol
	if symbol == "" {
		symbol = "XAUUSD"
	}

	out := make([]*Trade, 0, req.Count)
	for range req.Count {
		lots := decimal.New(int64(rand.IntN(500)+1), -2) // 0.01..5.00
		if req.Lots != "" {
			v, err := decimal.NewFromString(req.Lots)
			if err != nil {
				return nil, fmt.Errorf("invalid lots")
			}
			lots = v
		}
		open := closeTime.Add(-time.Duration(rand.IntN(240)+1) * time.Minute)
		t, err := b.state.AddTrade(brokerv1.TradeLine{
			AccountNumber: acc.AccountNumber, Symbol: symbol, Lots: lots,
			OpenTime: &open, CloseTime: closeTime,
			RebateAmount: lots.Mul(perLot).Truncate(6), RebateCurrency: acc.Currency,
		})
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

type clawbackRequest struct {
	Ticket string `json:"ticket"`
	// Amount in the account currency; default: the whole rebate still left.
	Amount string `json:"amount"`
	Reason string `json:"reason"`
	// StatementDate the recall is settled on (YYYY-MM-DD); default today UTC.
	StatementDate string `json:"statement_date"`
}

func (b *Broker) createClawback(w http.ResponseWriter, r *http.Request) {
	var req clawbackRequest
	if !decode(w, r, &req) {
		return
	}
	trade, ok := b.state.Trade(req.Ticket)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown ticket"})
		return
	}
	amount := trade.RebateAmount
	if req.Amount != "" {
		v, err := decimal.NewFromString(req.Amount)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid amount"})
			return
		}
		amount = v
	}
	if req.Reason == "" {
		req.Reason = "SCALPING"
	}
	if req.StatementDate == "" {
		req.StatementDate = b.now().UTC().Format(time.DateOnly)
	}
	cb, err := b.state.AddClawback(req.Ticket, amount, strings.ToUpper(req.Reason), req.StatementDate)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"clawback": cb,
		"note":     "clawbacks are settled on the daily statement of " + cb.StatementDate + "; pull or upload it to apply",
	})
}

// pushAll re-sends every client, account and trade (idempotent on the
// Zentrix side), e.g. after Zentrix was down.
func (b *Broker) pushAll(w http.ResponseWriter, r *http.Request) {
	st, err := b.state.Statement(b.now().UTC().Format(time.DateOnly))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	var events []brokerv1.WebhookEvent
	for _, c := range st.Clients {
		events = append(events, b.event(brokerv1.EventClientUpsert, c))
	}
	for _, a := range st.Accounts {
		events = append(events, b.event(brokerv1.EventAccountUpsert, a))
	}
	b.state.mu.Lock()
	for _, t := range b.state.Trades {
		events = append(events, b.event(brokerv1.EventTradeClosed, t.TradeLine))
	}
	b.state.mu.Unlock()

	var results []PushResult
	for start := 0; start < len(events); start += brokerv1.MaxWebhookEvents {
		end := min(start+brokerv1.MaxWebhookEvents, len(events))
		results = append(results, b.push(r.Context(), events[start:end]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": len(events), "webhooks": results})
}

// seed creates the spec's example, each with a USD account: Minh is the
// broker's partner (the future F0); Lan (future F1) and Hùng (future F2) are
// plain clients, their tier comes from referral codes inside Zentrix.
func (b *Broker) seed(w http.ResponseWriter, r *http.Request) {
	people := []clientRequest{
		{ClientID: "sim-minh", Email: "minh@sim.local", Name: "Nguyễn Văn Minh", IsPartner: true, PartnerCode: "P-MINH", OpenAccount: "USD"},
		{ClientID: "sim-lan", Email: "lan@sim.local", Name: "Trần Thị Lan", OpenAccount: "USD"},
		{ClientID: "sim-hung", Email: "hung@sim.local", Name: "Trần Văn Hùng", OpenAccount: "USD"},
	}
	var out []map[string]any
	for _, p := range people {
		if _, exists := b.state.Client(p.ClientID); exists {
			continue
		}
		res, err := b.addClient(r.Context(), p)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		out = append(out, res)
	}
	writeJSON(w, http.StatusOK, map[string]any{"created": out})
}

func (b *Broker) getState(w http.ResponseWriter, _ *http.Request) {
	b.state.mu.Lock()
	defer b.state.mu.Unlock()
	writeJSON(w, http.StatusOK, b.state)
}

func (b *Broker) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"service": "broker-sim", "status": "UP"})
}

// --- pull ---

func (b *Broker) statement(w http.ResponseWriter, r *http.Request) {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(token), []byte(b.statementToken)) != 1 {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid token"})
		return
	}
	st, err := b.state.Statement(r.URL.Query().Get("date"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil && err != io.EOF {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON: " + err.Error()})
		return false
	}
	return true
}
