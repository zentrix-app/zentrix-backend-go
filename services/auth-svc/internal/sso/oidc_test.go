package sso

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
)

const (
	testClientID     = "zentrix-test"
	testClientSecret = "s3cret"
	testRedirect     = "http://localhost:3000/auth/sso/callback"
	testCode         = "auth-code-1"
)

// fakeIdP is a minimal OIDC provider: discovery, JWKS and a token endpoint
// that enforces client credentials and PKCE.
type fakeIdP struct {
	t       *testing.T
	server  *httptest.Server
	signKey *rsa.PrivateKey // key used to sign id_tokens
	jwksKey *rsa.PublicKey  // key published in JWKS

	mu        sync.Mutex
	challenge string
	nonce     string
	claims    jwt.MapClaims  // overrides merged into the id_token
	metadata  map[string]any // overrides merged into the discovery document
}

func newFakeIdP(t *testing.T) *fakeIdP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	idp := &fakeIdP{t: t, signKey: key, jwksKey: &key.PublicKey}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", idp.discovery)
	mux.HandleFunc("/jwks", idp.jwks)
	mux.HandleFunc("/token", idp.token)
	idp.server = httptest.NewServer(mux)
	t.Cleanup(idp.server.Close)
	return idp
}

func (i *fakeIdP) issuer() string { return i.server.URL }

func (i *fakeIdP) discovery(w http.ResponseWriter, _ *http.Request) {
	doc := map[string]any{
		"issuer":                                i.issuer(),
		"authorization_endpoint":                i.issuer() + "/authorize",
		"token_endpoint":                        i.issuer() + "/token",
		"jwks_uri":                              i.issuer() + "/jwks",
		"id_token_signing_alg_values_supported": []string{"RS256"},
	}
	maps.Copy(doc, i.metadata)
	_ = json.NewEncoder(w).Encode(doc)
}

func (i *fakeIdP) jwks(w http.ResponseWriter, _ *http.Request) {
	pub := i.jwksKey
	_ = json.NewEncoder(w).Encode(map[string]any{
		"keys": []map[string]string{{
			"kty": "RSA",
			"kid": "k1",
			"use": "sig",
			"alg": "RS256",
			"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
		}},
	})
}

func (i *fakeIdP) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id != testClientID || secret != testClientSecret {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_client"})
		return
	}
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	i.mu.Lock()
	challenge, nonce, overrides := i.challenge, i.nonce, i.claims
	i.mu.Unlock()
	if r.PostForm.Get("code") != testCode || base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
		return
	}

	now := time.Now()
	claims := jwt.MapClaims{
		"iss":            i.issuer(),
		"sub":            "exn-8f3a21",
		"aud":            testClientID,
		"exp":            now.Add(5 * time.Minute).Unix(),
		"iat":            now.Unix(),
		"nonce":          nonce,
		"email":          "Hung@Gmail.com",
		"email_verified": true,
		"name":           "Trần Văn Hùng",
	}
	for k, v := range overrides {
		claims[k] = v
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = "k1"
	signed, err := tok.SignedString(i.signKey)
	if err != nil {
		i.t.Fatal(err)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": "at",
		"token_type":   "Bearer",
		"expires_in":   300,
		"id_token":     signed,
	})
}

// authorize simulates the browser visiting the authorization URL: the IdP
// remembers the PKCE challenge and nonce, and returns the state.
func (i *fakeIdP) authorize(t *testing.T, authURL string) string {
	t.Helper()
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		t.Fatalf("PKCE missing from authorization URL: %s", authURL)
	}
	if q.Get("redirect_uri") != testRedirect || q.Get("client_id") != testClientID {
		t.Fatalf("unexpected authorization URL: %s", authURL)
	}
	i.mu.Lock()
	i.challenge, i.nonce = q.Get("code_challenge"), q.Get("nonce")
	i.mu.Unlock()
	return q.Get("state")
}

func newTestClient(t *testing.T) *Client {
	t.Helper()
	c, err := security.NewCipher(bytes.Repeat([]byte{3}, 32))
	if err != nil {
		t.Fatal(err)
	}
	client, err := NewClient(c, Config{AllowedRedirectURIs: []string{testRedirect}, AllowPrivateHosts: true})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func testTenant(idp *fakeIdP) Tenant {
	return Tenant{ID: "t-exness", Issuer: idp.issuer(), ClientID: testClientID, ClientSecret: testClientSecret}
}

func TestLoginHappyPath(t *testing.T) {
	idp := newFakeIdP(t)
	client := newTestClient(t)
	tenant := testTenant(idp)
	ctx := context.Background()

	authURL, ticket, err := client.Authorize(ctx, tenant, testRedirect)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	state := idp.authorize(t, authURL)

	ident, err := client.Exchange(ctx, tenant, testCode, state, ticket, "")
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	if ident.Subject != "exn-8f3a21" || ident.Email != "hung@gmail.com" || !ident.EmailVerified || ident.Name != "Trần Văn Hùng" {
		t.Fatalf("unexpected identity: %+v", ident)
	}
}

func TestAuthorizeRejectsUnknownRedirect(t *testing.T) {
	idp := newFakeIdP(t)
	client := newTestClient(t)
	_, _, err := client.Authorize(context.Background(), testTenant(idp), "https://evil.example/cb")
	if !errors.Is(err, ErrRedirectNotAllowed) {
		t.Fatalf("got %v", err)
	}
}

func TestExchangeRejections(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(idp *fakeIdP, client *Client, tenant *Tenant, state, ticket *string)
		wantErr error
	}{
		{
			name:    "state mismatch (login CSRF)",
			mutate:  func(_ *fakeIdP, _ *Client, _ *Tenant, state, _ *string) { *state = "attacker-state" },
			wantErr: ErrStateMismatch,
		},
		{
			name: "tampered ticket",
			mutate: func(_ *fakeIdP, _ *Client, _ *Tenant, _, ticket *string) {
				*ticket = (*ticket)[:len(*ticket)-4] + "AAAA"
			},
			wantErr: ErrInvalidTicket,
		},
		{
			name:    "ticket issued for another tenant",
			mutate:  func(_ *fakeIdP, _ *Client, tenant *Tenant, _, _ *string) { tenant.ID = "t-xm" },
			wantErr: ErrInvalidTicket,
		},
		{
			name:    "ticket issued under another issuer",
			mutate:  func(_ *fakeIdP, _ *Client, tenant *Tenant, _, _ *string) { tenant.Issuer = newFakeIdP(t).issuer() },
			wantErr: ErrInvalidTicket,
		},
		{
			name:    "ticket issued under another client id",
			mutate:  func(_ *fakeIdP, _ *Client, tenant *Tenant, _, _ *string) { tenant.ClientID = "other-client" },
			wantErr: ErrInvalidTicket,
		},
		{
			name: "ticket for a callback now reserved for another tenant",
			mutate: func(_ *fakeIdP, client *Client, _ *Tenant, _, _ *string) {
				client.redirects, _ = parseRedirects([]string{"xm=" + testRedirect}, "", "")
			},
			wantErr: ErrInvalidTicket,
		},
		{
			name: "expired ticket",
			mutate: func(_ *fakeIdP, client *Client, _ *Tenant, _, _ *string) {
				client.now = func() time.Time { return time.Now().Add(11 * time.Minute) }
			},
			wantErr: ErrInvalidTicket,
		},
		{
			name: "id_token signed with a key not in JWKS",
			mutate: func(idp *fakeIdP, _ *Client, _ *Tenant, _, _ *string) {
				other, _ := rsa.GenerateKey(rand.Reader, 2048)
				idp.signKey = other
			},
			wantErr: ErrInvalidIDToken,
		},
		{
			name: "id_token for another client (audience)",
			mutate: func(idp *fakeIdP, _ *Client, _ *Tenant, _, _ *string) {
				idp.claims = jwt.MapClaims{"aud": "some-other-client"}
			},
			wantErr: ErrInvalidIDToken,
		},
		{
			name: "id_token replayed with another nonce",
			mutate: func(idp *fakeIdP, _ *Client, _ *Tenant, _, _ *string) {
				idp.claims = jwt.MapClaims{"nonce": "old-nonce"}
			},
			wantErr: ErrInvalidIDToken,
		},
		{
			name: "wrong client secret",
			mutate: func(_ *fakeIdP, _ *Client, tenant *Tenant, _, _ *string) {
				tenant.ClientSecret = "wrong"
			},
			wantErr: ErrTokenExchange,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			idp := newFakeIdP(t)
			client := newTestClient(t)
			tenant := testTenant(idp)
			ctx := context.Background()

			authURL, ticket, err := client.Authorize(ctx, tenant, testRedirect)
			if err != nil {
				t.Fatalf("authorize: %v", err)
			}
			state := idp.authorize(t, authURL)

			tc.mutate(idp, client, &tenant, &state, &ticket)
			if _, err := client.Exchange(ctx, tenant, testCode, state, ticket, ""); !errors.Is(err, tc.wantErr) {
				t.Fatalf("want %v, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestParseBoolClaim(t *testing.T) {
	for raw, want := range map[string]bool{`true`: true, `"true"`: true, `false`: false, `"no"`: false, ``: false} {
		if got := parseBoolClaim(json.RawMessage(raw)); got != want {
			t.Errorf("%q: got %v", raw, got)
		}
	}
}

func TestAuthorizeRejectsUnsafeEndpoints(t *testing.T) {
	const js = "javascript://broker.example/%0aalert(document.cookie)"
	for _, endpoint := range []string{"authorization_endpoint", "token_endpoint", "jwks_uri"} {
		for _, bad := range []string{js, "ftp://broker.example/x", "/relative", ""} {
			idp := newFakeIdP(t)
			idp.metadata = map[string]any{endpoint: bad}
			if authURL, _, err := newTestClient(t).Authorize(context.Background(), testTenant(idp), testRedirect); err == nil {
				t.Errorf("%s %q accepted: %s", endpoint, bad, authURL)
			}
		}
	}
	// Outside local even the issuer's own http endpoints are refused.
	idp := newFakeIdP(t)
	client := newTestClient(t)
	client.private = false
	if _, _, err := client.Authorize(context.Background(), testTenant(idp), testRedirect); err == nil {
		t.Error("http endpoints accepted outside local")
	}
}

func TestExchangeChecksResponseIssuer(t *testing.T) {
	for _, tc := range []struct {
		name       string
		advertised bool
		iss        func(issuer string) string
		ok         bool
	}{
		{"not advertised, absent", false, func(string) string { return "" }, true},
		{"not advertised, right", false, func(i string) string { return i }, true},
		{"not advertised, wrong", false, func(string) string { return "https://evil.example" }, false},
		{"advertised, right", true, func(i string) string { return i }, true},
		{"advertised, absent", true, func(string) string { return "" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			idp, client, ctx := newFakeIdP(t), newTestClient(t), context.Background()
			idp.metadata = map[string]any{"authorization_response_iss_parameter_supported": tc.advertised}
			authURL, ticket, err := client.Authorize(ctx, testTenant(idp), testRedirect)
			if err != nil {
				t.Fatal(err)
			}
			_, err = client.Exchange(ctx, testTenant(idp), testCode, idp.authorize(t, authURL), ticket, tc.iss(idp.issuer()))
			if tc.ok != (err == nil) || (!tc.ok && !errors.Is(err, ErrIssuerMismatch)) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestRedirectBinding(t *testing.T) {
	r, err := parseRedirects([]string{"https://app.example/cb", "http://localhost:3000/cb", "XM=https://xm.example/cb?a=b"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		code, uri string
		want      bool
	}{
		{"sim", "https://app.example/cb", true},
		{"sim", "http://localhost:3000/cb", true},
		{"sim", "https://xm.example/cb?a=b", false},
		{"xm", "https://xm.example/cb?a=b", true},
		{"xm", "https://app.example/cb", false},
		{"", "https://xm.example/cb?a=b", false},
	} {
		if got := r.allows(tc.code, tc.uri); got != tc.want {
			t.Errorf("%s at %s = %v", tc.code, tc.uri, got)
		}
	}
	c := &Client{redirects: r}
	if got := c.SharedWith("sim", []string{"sim", "xm"}); got != nil {
		t.Errorf("sim shares with %v", got)
	}
	if got := c.SharedWith("sim", []string{"exness", "sim", "xm"}); len(got) != 1 || got[0] != "exness" {
		t.Errorf("sim shares with %v", got)
	}
	for _, bad := range [][]string{
		{"https://app.example/cb", "xm=https://APP.example:443/xm/cb"},
		{"a=https://app.example/a", "b=https://app.example/b"},
		{"xm=javascript:alert(1)"},
		{"not a url"},
	} {
		if _, err := parseRedirects(bad, "", ""); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestTenantRedirectTemplate(t *testing.T) {
	const template = "https://{code}-portal.example/cb"
	r, err := parseRedirects([]string{"https://app.example/cb", "http://localhost:3000/cb", "xm=https://xm.example/cb"}, template, "Sim")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		code, uri string
		want      bool
	}{
		{"sim", "https://app.example/cb", true},
		{"SIM", "http://localhost:3000/cb", true},
		{"sim", "https://sim-portal.example/cb", false},
		{"xm", "https://xm.example/cb", true},
		{"xm", "https://xm-portal.example/cb", false},
		{"new-one", "https://new-one-portal.example/cb", true},
		{"New-One", "https://new-one-portal.example/cb", true},
		{"new-one", "https://app.example/cb", false},
		{"new-one", "https://other-portal.example/cb", false},
		{"new-one", "https://new-one-portal.example/cb/", false},
	} {
		if got := r.allows(tc.code, tc.uri); got != tc.want {
			t.Errorf("%s at %s = %v", tc.code, tc.uri, got)
		}
	}
	c := &Client{redirects: r}
	if got := c.SharedWith("new-one", []string{"new-one", "sim", "other", "xm"}); got != nil {
		t.Errorf("new-one shares with %v", got)
	}
	// An own entry may sit on the origin the template would give the same tenant.
	if _, err := parseRedirects([]string{"xm=https://xm-portal.example/other"}, template, ""); err != nil {
		t.Error(err)
	}

	for name, bad := range map[string]struct {
		entries         []string
		template, owner string
	}{
		"entry without an owner":         {[]string{"https://app.example/cb"}, template, ""},
		"entry on another tenant's host": {[]string{"xm=https://sim-portal.example/cb"}, template, ""},
		"no placeholder":                 {nil, "https://app.example/cb", "sim"},
		"two placeholders":               {nil, "https://{code}.{code}.example/cb", "sim"},
		"code only in the path":          {nil, "https://app.example/{code}/cb", "sim"},
		"not http":                       {nil, "ftp://{code}.example/cb", "sim"},
	} {
		if _, err := parseRedirects(bad.entries, bad.template, bad.owner); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
