package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts/brokerv1"
	"golang.org/x/oauth2"
)

const testRedirect = "http://localhost:3000/auth/sso/callback"

type harness struct {
	sim      *httptest.Server
	zentrix  *httptest.Server // stands in for broker-svc's webhook endpoint
	received []brokerv1.WebhookEnvelope
	state    *State
	broker   *Broker
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{}
	secret := []byte("0123456789abcdef0123456789abcdef")

	// Fake broker-svc: verifies exactly what broker-svc verifies.
	h.zentrix = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if err := brokerv1.Verify(secret, r.Header.Get(brokerv1.HeaderTimestamp), r.Header.Get(brokerv1.HeaderSignature), body, time.Now()); err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		var env brokerv1.WebhookEnvelope
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&env); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		h.received = append(h.received, env)
		writeJSON(w, http.StatusOK, map[string]int{"accepted": len(env.Events)})
	}))
	t.Cleanup(h.zentrix.Close)

	h.state, _ = LoadState(filepath.Join(t.TempDir(), "state.json"))
	mux := http.NewServeMux()
	h.sim = httptest.NewServer(mux)
	t.Cleanup(h.sim.Close)

	idp, err := NewIdP(h.sim.URL, "zentrix-local", "", []string{testRedirect}, h.state)
	if err != nil {
		t.Fatal(err)
	}
	h.broker = &Broker{
		state: h.state, webhookURL: h.zentrix.URL, webhookSecret: secret,
		statementToken: "tok", http: h.zentrix.Client(), now: time.Now,
	}
	idp.Register(mux)
	h.broker.Register(mux)
	return h
}

func (h *harness) post(t *testing.T, path string, body any) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(body)
	resp, err := http.Post(h.sim.URL+path, "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST %s: %d %v", path, resp.StatusCode, out)
	}
	return out
}

func (h *harness) statement(t *testing.T, date, token string) (*brokerv1.Statement, int) {
	t.Helper()
	req, _ := http.NewRequest("GET", h.sim.URL+"/statements?date="+date, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode
	}
	var st brokerv1.Statement
	dec := json.NewDecoder(resp.Body)
	dec.DisallowUnknownFields() // the same strictness as broker-svc's fetcher
	if err := dec.Decode(&st); err != nil {
		t.Fatal(err)
	}
	return &st, resp.StatusCode
}

// TestSSOWithTheLibrariesAuthSvcUses runs the login like auth-svc does
// (go-oidc + oauth2, PKCE, nonce) against the simulator.
func TestSSOWithTheLibrariesAuthSvcUses(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	ctx := context.Background()

	provider, err := oidc.NewProvider(ctx, h.sim.URL)
	if err != nil {
		t.Fatal(err)
	}
	cfg := oauth2.Config{ClientID: "zentrix-local", Endpoint: provider.Endpoint(), RedirectURL: testRedirect, Scopes: []string{oidc.ScopeOpenID, "email", "profile"}}
	verifier := oauth2.GenerateVerifier()
	authURL := cfg.AuthCodeURL("state-1", oidc.Nonce("nonce-1"), oauth2.S256ChallengeOption(verifier))

	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	// Without login_hint the broker shows its sign-in page.
	resp, err := noFollow.Get(authURL)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(page), "Trần Văn Hùng") {
		t.Fatalf("login page: %d", resp.StatusCode)
	}

	// Picking a client on that page (form POST) redirects back with the code.
	form := url.Values{}
	u, _ := url.Parse(authURL)
	for k, v := range u.Query() {
		if k == "client_id" {
			form.Set("oidc_client_id", v[0])
			continue
		}
		form.Set(k, v[0])
	}
	form.Set("client_id", "sim-hung")
	resp, err = noFollow.PostForm(h.sim.URL+"/authorize", form)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("authorize: %d", resp.StatusCode)
	}
	back, _ := url.Parse(resp.Header.Get("Location"))
	if back.Query().Get("state") != "state-1" || !strings.HasPrefix(back.String(), testRedirect) {
		t.Fatalf("redirect %s", back)
	}

	tok, err := cfg.Exchange(ctx, back.Query().Get("code"), oauth2.VerifierOption(verifier))
	if err != nil {
		t.Fatal(err)
	}
	idToken, err := provider.Verifier(&oidc.Config{ClientID: "zentrix-local"}).Verify(ctx, tok.Extra("id_token").(string))
	if err != nil {
		t.Fatal(err)
	}
	var claims struct {
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
	}
	_ = idToken.Claims(&claims)
	if idToken.Subject != "sim-hung" || idToken.Nonce != "nonce-1" || claims.Email != "hung@sim.local" || !claims.EmailVerified {
		t.Fatalf("id_token sub=%s nonce=%s claims=%+v", idToken.Subject, idToken.Nonce, claims)
	}

	// The code is single use.
	if _, err := cfg.Exchange(ctx, back.Query().Get("code"), oauth2.VerifierOption(verifier)); err == nil {
		t.Fatal("authorization code replay accepted")
	}
}

func TestIdPRefusesBadRequests(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	base := url.Values{
		"client_id": {"zentrix-local"}, "redirect_uri": {testRedirect}, "response_type": {"code"},
		"state": {"s"}, "code_challenge": {"c"}, "code_challenge_method": {"S256"}, "login_hint": {"sim-hung"},
	}
	cases := map[string]func(v url.Values){
		"unregistered redirect": func(v url.Values) { v.Set("redirect_uri", "https://evil.example/cb") },
		"no PKCE":               func(v url.Values) { v.Del("code_challenge") },
		"plain PKCE":            func(v url.Values) { v.Set("code_challenge_method", "plain") },
		"unknown client_id":     func(v url.Values) { v.Set("client_id", "other") },
		"unknown broker client": func(v url.Values) { v.Set("login_hint", "nobody") },
	}
	for name, mutate := range cases {
		v := url.Values{}
		for k, vv := range base {
			v[k] = append([]string(nil), vv...)
		}
		mutate(v)
		resp, err := noFollow.Get(h.sim.URL + "/authorize?" + v.Encode())
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status %d", name, resp.StatusCode)
		}
	}
}

func TestSeedPushesSignedWebhooksBrokerSvcAccepts(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	if len(h.received) != 3 {
		t.Fatalf("webhooks received %d, want 3", len(h.received))
	}
	for _, env := range h.received {
		if len(env.Events) != 2 || env.Events[0].EventType != brokerv1.EventClientUpsert || env.Events[1].EventType != brokerv1.EventAccountUpsert {
			t.Fatalf("envelope %+v", env)
		}
		var acc brokerv1.AccountUpsert
		if err := json.Unmarshal(env.Events[1].Data, &acc); err != nil || acc.Validate() != nil {
			t.Fatalf("account %+v: %v", acc, err)
		}
	}
	// Seeding twice creates nothing new.
	h.post(t, "/sim/seed", nil)
	if len(h.received) != 3 {
		t.Fatal("seed must be idempotent")
	}
}

func accountOf(t *testing.T, h *harness, clientID string) string {
	t.Helper()
	for n, a := range h.state.Accounts {
		if a.ClientID == clientID {
			return n
		}
	}
	t.Fatalf("no account for %s", clientID)
	return ""
}

func TestDroppedWebhookIsRecoveredByStatementWithClawback(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	acc := accountOf(t, h, "sim-hung")
	day := "2026-10-22"

	// One trade delivered, one dropped (the broker's webhook failed).
	h.post(t, "/sim/trades", map[string]any{"account_number": acc, "lots": "125", "close_time": day + "T09:00:00Z"})
	h.post(t, "/sim/trades", map[string]any{"account_number": acc, "lots": "1.5", "close_time": day + "T10:00:00Z", "drop_webhook": true})
	if len(h.received) != 4 {
		t.Fatalf("webhooks %d, want 3 seed + 1 trade", len(h.received))
	}

	var delivered *Trade
	for _, tr := range h.state.Trades {
		if tr.WebhookDelivered {
			delivered = tr
		}
	}
	if delivered == nil || !delivered.RebateAmount.Equal(decimal.RequireFromString("1000")) {
		t.Fatalf("125 lots x 8 USD must pay 1000, got %+v", delivered)
	}
	h.post(t, "/sim/clawbacks", map[string]any{"ticket": delivered.Ticket, "amount": "200", "statement_date": day})

	st, status := h.statement(t, day, "tok")
	if status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	if err := st.ValidateHeader(); err != nil {
		t.Fatalf("statement would be rejected by broker-svc: %v", err)
	}
	if len(st.Trades) != 2 || len(st.Clawbacks) != 1 || len(st.Accounts) != 3 || len(st.Clients) != 3 {
		t.Fatalf("statement trades %d clawbacks %d accounts %d clients %d", len(st.Trades), len(st.Clawbacks), len(st.Accounts), len(st.Clients))
	}
	for _, tr := range st.Trades {
		if err := tr.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	if cb := st.Clawbacks[0]; cb.OriginalTicket != delivered.Ticket || cb.ID(day) != "CB-"+day+"-"+delivered.Ticket || cb.Validate() != nil {
		t.Fatalf("clawback %+v", cb)
	}

	// Another day has no trades; a wrong token gets nothing.
	if other, _ := h.statement(t, "2026-10-21", "tok"); len(other.Trades) != 0 || other.ValidateHeader() != nil {
		t.Fatal("other day")
	}
	if _, status := h.statement(t, day, "wrong"); status != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", status)
	}
}

func TestClawbackRulesAndCentAccount(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	cent := h.post(t, "/sim/accounts", map[string]any{"client_id": "sim-hung", "currency": "USC"})
	number := cent["account"].(map[string]any)["account_number"].(string)
	h.post(t, "/sim/trades", map[string]any{"account_number": number, "lots": "1", "close_time": "2026-10-22T09:00:00Z"})
	tr := h.state.Trades[0]
	if tr.RebateCurrency != "USC" || !tr.RebateAmount.Equal(decimal.NewFromInt(800)) {
		t.Fatalf("cent account must pay 800 USC per lot, got %s %s", tr.RebateAmount, tr.RebateCurrency)
	}

	if _, err := h.state.AddClawback(tr.Ticket, decimal.NewFromInt(500), "SCALPING", "2026-10-22"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.state.AddClawback(tr.Ticket, decimal.NewFromInt(1), "SCALPING", "2026-10-22"); err == nil {
		t.Fatal("two clawbacks of one order on one statement accepted")
	}
	if _, err := h.state.AddClawback(tr.Ticket, decimal.NewFromInt(301), "SCALPING", "2026-10-23"); err == nil {
		t.Fatal("recalling more than paid accepted")
	}
	if _, err := h.state.AddClawback(tr.Ticket, decimal.NewFromInt(300), "SCALPING", "2026-10-23"); err != nil {
		t.Fatalf("recalling the rest on the next statement: %v", err)
	}
	st, _ := h.statement(t, "2026-10-22", "tok")
	if st.ValidateHeader() != nil || !st.Totals.RebateTotalUsd.Equal(decimal.NewFromInt(8)) || !st.Totals.ClawbackTotalUsd.Equal(decimal.NewFromInt(5)) {
		t.Fatalf("USC must be converted in totals: %+v", st.Totals)
	}
}

func TestStateSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	st, _ := LoadState(path)
	if _, err := st.UpsertClient(Client{ClientID: "c1", Email: "c1@sim.local"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.OpenAccount("c1", "MT4", "USD"); err != nil {
		t.Fatal(err)
	}
	again, err := LoadState(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := again.Client("c1"); !ok || len(again.Accounts) != 1 || again.NextAccount != st.NextAccount {
		t.Fatal("state not restored")
	}
}

func TestSetupKeepsSecretsAndWritesSeed(t *testing.T) {
	dir := t.TempDir()
	if err := setup([]string{"-dir", dir}); err != nil {
		t.Fatal(err)
	}
	first, _ := readEnvFile(filepath.Join(dir, ".sim.env"))
	if err := setup([]string{"-dir", dir}); err != nil {
		t.Fatal(err)
	}
	second, _ := readEnvFile(filepath.Join(dir, ".sim.env"))
	if first["SIM_WEBHOOK_SECRET"] == "" || first["SIM_WEBHOOK_SECRET"] != second["SIM_WEBHOOK_SECRET"] || first["SIM_ADMIN_PASSWORD"] != second["SIM_ADMIN_PASSWORD"] {
		t.Fatal("re-running setup must keep the secrets")
	}
	if !strings.Contains(second["BROKER_WEBHOOK_SECRETS"], "sim:"+simTenantID+":"+second["SIM_WEBHOOK_SECRET"]) {
		t.Fatal("broker-svc webhook config does not match the simulator secret")
	}
	sql, _ := os.ReadFile(filepath.Join(dir, ".sim-seed.sql"))
	if !strings.Contains(string(sql), simTenantID) || strings.Contains(string(sql), second["SIM_ADMIN_PASSWORD"]) {
		t.Fatal("seed must contain the tenant and only the password hash")
	}
}

func TestTokenEndpointEnforcesPKCEAndRedirect(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	ctx := context.Background()
	provider, err := oidc.NewProvider(ctx, h.sim.URL)
	if err != nil {
		t.Fatal(err)
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	codeFor := func(cfg oauth2.Config, verifier string) string {
		u := cfg.AuthCodeURL("s", oauth2.S256ChallengeOption(verifier), oauth2.SetAuthURLParam("login_hint", "sim-hung"))
		resp, err := noFollow.Get(u)
		if err != nil || resp.StatusCode != http.StatusFound {
			t.Fatalf("authorize: %v %v", resp.StatusCode, err)
		}
		resp.Body.Close()
		back, _ := url.Parse(resp.Header.Get("Location"))
		return back.Query().Get("code")
	}
	cfg := oauth2.Config{ClientID: "zentrix-local", Endpoint: provider.Endpoint(), RedirectURL: testRedirect, Scopes: []string{oidc.ScopeOpenID}}

	// A stolen code is useless without the verifier.
	code := codeFor(cfg, oauth2.GenerateVerifier())
	if _, err := cfg.Exchange(ctx, code, oauth2.VerifierOption(oauth2.GenerateVerifier())); err == nil {
		t.Fatal("wrong PKCE verifier accepted")
	}

	// The redirect_uri must be the one the code was issued for.
	verifier := oauth2.GenerateVerifier()
	code = codeFor(cfg, verifier)
	other := cfg
	other.RedirectURL = "http://localhost:3000/other"
	if _, err := other.Exchange(ctx, code, oauth2.VerifierOption(verifier)); err == nil {
		t.Fatal("mismatching redirect_uri accepted")
	}
}
