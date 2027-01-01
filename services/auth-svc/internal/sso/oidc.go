// Package sso implements the broker OIDC login: Authorization Code + PKCE,
// with the state, nonce and PKCE verifier carried in an encrypted login ticket
// so auth-svc stays stateless.
package sso

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/netguard"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"golang.org/x/oauth2"
)

// AAD labels keep a value sealed for one purpose from being opened as another.
var (
	ticketAAD       = []byte("sso.login_ticket")
	ClientSecretAAD = []byte("tenant.sso_client_secret")
)

var (
	ErrRedirectNotAllowed = errors.New("redirect_uri is not allowed")
	ErrInvalidTicket      = errors.New("invalid or expired login ticket")
	ErrStateMismatch      = errors.New("state does not match login ticket")
	ErrIssuerMismatch     = errors.New("authorization response came from another issuer")
	ErrTenantNotSSO       = errors.New("tenant has no SSO configuration")
	ErrTokenExchange      = errors.New("authorization code exchange failed")
	ErrInvalidIDToken     = errors.New("invalid id_token")
)

// Tenant is the per-broker OIDC client configuration (secret already decrypted).
type Tenant struct {
	Code         string
	ID           string
	Issuer       string
	ClientID     string
	ClientSecret string
}

// Identity is what the broker asserts about the user, taken only from a verified id_token.
type Identity struct {
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
}

// Config configures the SSO client.
type Config struct {
	// AllowedRedirectURIs is the exact-match allowlist of frontend callback URLs, each optionally bound as "code=url".
	AllowedRedirectURIs []string
	// TenantRedirectURI is a callback with "{code}" in its host, used by every tenant without its own entry; empty turns it off.
	TenantRedirectURI string
	// DefaultTenant owns the entries without a code while TenantRedirectURI is set.
	DefaultTenant string
	TicketTTL     time.Duration
	HTTPTimeout   time.Duration
	// AllowPrivateHosts permits http and internal brokers; only for local/development.
	AllowPrivateHosts bool
}

// Client performs broker OIDC logins. Safe for concurrent use.
type Client struct {
	cipher     *security.Cipher
	redirects  redirects
	ticketTTL  time.Duration
	httpClient *http.Client
	private    bool
	now        func() time.Time

	mu        sync.Mutex
	providers map[string]*provider
}

type provider struct {
	*oidc.Provider
	// sendsIss is true when the broker promises an iss parameter on every authorization response (RFC 9207).
	sendsIss bool
}

func NewClient(cipher *security.Cipher, cfg Config) (*Client, error) {
	if cfg.TicketTTL <= 0 {
		cfg.TicketTTL = 10 * time.Minute
	}
	if cfg.HTTPTimeout <= 0 {
		cfg.HTTPTimeout = 10 * time.Second
	}
	allowed, err := parseRedirects(cfg.AllowedRedirectURIs, cfg.TenantRedirectURI, cfg.DefaultTenant)
	if err != nil {
		return nil, err
	}
	return &Client{
		cipher:     cipher,
		redirects:  allowed,
		ticketTTL:  cfg.TicketTTL,
		httpClient: netguard.NewHTTPClient(cfg.HTTPTimeout, cfg.AllowPrivateHosts),
		private:    cfg.AllowPrivateHosts,
		now:        time.Now,
		providers:  make(map[string]*provider),
	}, nil
}

type loginTicket struct {
	TenantID    string `json:"tid"`
	Issuer      string `json:"iss"`
	ClientID    string `json:"cid"`
	State       string `json:"st"`
	Nonce       string `json:"nn"`
	Verifier    string `json:"cv"`
	RedirectURI string `json:"ru"`
	ExpiresAt   int64  `json:"exp"`
}

// Authorize builds the broker authorization URL and the login ticket the
// frontend must send back together with the code and state.
func (c *Client) Authorize(ctx context.Context, tenant Tenant, redirectURI string) (authURL, ticket string, err error) {
	if !c.redirects.allows(tenant.Code, redirectURI) {
		return "", "", ErrRedirectNotAllowed
	}
	if tenant.Issuer == "" || tenant.ClientID == "" {
		return "", "", ErrTenantNotSSO
	}
	provider, err := c.provider(ctx, tenant.Issuer)
	if err != nil {
		return "", "", err
	}

	t := loginTicket{
		TenantID:    tenant.ID,
		Issuer:      tenant.Issuer,
		ClientID:    tenant.ClientID,
		State:       randomToken(),
		Nonce:       randomToken(),
		Verifier:    oauth2.GenerateVerifier(),
		RedirectURI: redirectURI,
		ExpiresAt:   c.now().Add(c.ticketTTL).Unix(),
	}
	raw, err := json.Marshal(t)
	if err != nil {
		return "", "", err
	}
	ticket, err = c.cipher.EncryptWithAAD(raw, ticketAAD)
	if err != nil {
		return "", "", err
	}

	authURL = c.oauthConfig(provider, tenant, redirectURI).AuthCodeURL(
		t.State,
		oidc.Nonce(t.Nonce),
		oauth2.S256ChallengeOption(t.Verifier),
	)
	return authURL, ticket, nil
}

// Exchange redeems the authorization code and returns the identity from the
// verified id_token (signature, issuer, audience, expiry and nonce). iss is the
// authorization response parameter of the same name, empty when the broker sent none.
func (c *Client) Exchange(ctx context.Context, tenant Tenant, code, state, ticket, iss string) (*Identity, error) {
	t, err := c.openTicket(ticket)
	if err != nil {
		return nil, err
	}
	// A login started under other SSO settings or a callback no longer allowed must start again.
	if t.TenantID != tenant.ID || t.Issuer != tenant.Issuer || t.ClientID != tenant.ClientID || !c.redirects.allows(tenant.Code, t.RedirectURI) {
		return nil, ErrInvalidTicket
	}
	if state == "" || subtle.ConstantTimeCompare([]byte(state), []byte(t.State)) != 1 {
		return nil, ErrStateMismatch
	}
	if code == "" {
		return nil, ErrTokenExchange
	}

	provider, err := c.provider(ctx, tenant.Issuer)
	if err != nil {
		return nil, err
	}
	if (iss != "" || provider.sendsIss) && iss != tenant.Issuer {
		return nil, fmt.Errorf("%w: got %q", ErrIssuerMismatch, iss)
	}

	httpCtx := oidc.ClientContext(ctx, c.httpClient)
	token, err := c.oauthConfig(provider, tenant, t.RedirectURI).Exchange(httpCtx, code, oauth2.VerifierOption(t.Verifier))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTokenExchange, err)
	}
	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		return nil, fmt.Errorf("%w: missing id_token", ErrInvalidIDToken)
	}

	idToken, err := provider.Verifier(&oidc.Config{ClientID: tenant.ClientID, Now: c.now}).Verify(httpCtx, rawIDToken)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidIDToken, err)
	}
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(t.Nonce)) != 1 {
		return nil, fmt.Errorf("%w: nonce mismatch", ErrInvalidIDToken)
	}
	if idToken.Subject == "" {
		return nil, fmt.Errorf("%w: missing sub", ErrInvalidIDToken)
	}

	var claims struct {
		Email         string          `json:"email"`
		EmailVerified json.RawMessage `json:"email_verified"`
		Name          string          `json:"name"`
	}
	if err := idToken.Claims(&claims); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidIDToken, err)
	}

	return &Identity{
		Subject:       idToken.Subject,
		Email:         strings.ToLower(strings.TrimSpace(claims.Email)),
		EmailVerified: parseBoolClaim(claims.EmailVerified),
		Name:          strings.TrimSpace(claims.Name),
	}, nil
}

func (c *Client) openTicket(ticket string) (*loginTicket, error) {
	raw, err := c.cipher.DecryptWithAAD(ticket, ticketAAD)
	if err != nil {
		return nil, ErrInvalidTicket
	}
	var t loginTicket
	if err := json.Unmarshal(raw, &t); err != nil {
		return nil, ErrInvalidTicket
	}
	if c.now().Unix() >= t.ExpiresAt {
		return nil, ErrInvalidTicket
	}
	return &t, nil
}

func (c *Client) oauthConfig(provider *provider, tenant Tenant, redirectURI string) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     tenant.ClientID,
		ClientSecret: tenant.ClientSecret,
		Endpoint:     provider.Endpoint(),
		RedirectURL:  redirectURI,
		Scopes:       []string{oidc.ScopeOpenID, "email", "profile"},
	}
}

// provider returns a cached provider per issuer. The cache matters because
// each provider keeps its own JWKS cache.
func (c *Client) provider(ctx context.Context, issuer string) (*provider, error) {
	c.mu.Lock()
	p, ok := c.providers[issuer]
	c.mu.Unlock()
	if ok {
		return p, nil
	}

	// The provider keeps this context for later JWKS refreshes, so it must not
	// be the request context (which is cancelled when the request ends).
	p, err := c.discover(context.WithoutCancel(ctx), issuer)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	c.providers[issuer] = p
	c.mu.Unlock()
	return p, nil
}

// discover reads the issuer's metadata without the cache; the result keeps ctx.
func (c *Client) discover(ctx context.Context, issuer string) (*provider, error) {
	discovered, err := oidc.NewProvider(oidc.ClientContext(ctx, c.httpClient), issuer)
	if err != nil {
		return nil, fmt.Errorf("oidc discovery for %s: %w", issuer, err)
	}
	var meta struct {
		AuthURL  string `json:"authorization_endpoint"`
		TokenURL string `json:"token_endpoint"`
		JWKSURL  string `json:"jwks_uri"`
		SendsIss bool   `json:"authorization_response_iss_parameter_supported"`
	}
	if err := discovered.Claims(&meta); err != nil {
		return nil, fmt.Errorf("oidc discovery for %s: %w", issuer, err)
	}
	// AuthURL is opened by the user's browser, so a javascript: or http: URL must stop here.
	for name, raw := range map[string]string{"authorization_endpoint": meta.AuthURL, "token_endpoint": meta.TokenURL, "jwks_uri": meta.JWKSURL} {
		if _, err := netguard.CheckURL(raw, c.private); err != nil {
			return nil, fmt.Errorf("oidc discovery for %s: %s %w", issuer, name, err)
		}
	}
	return &provider{Provider: discovered, sendsIss: meta.SendsIss}, nil
}

// Some brokers send email_verified as the string "true".
func parseBoolClaim(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		return b
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		v, _ := strconv.ParseBool(s)
		return v
	}
	return false
}

func randomToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
