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
	ErrTenantNotSSO       = errors.New("tenant has no SSO configuration")
	ErrTokenExchange      = errors.New("authorization code exchange failed")
	ErrInvalidIDToken     = errors.New("invalid id_token")
)

// Tenant is the per-broker OIDC client configuration (secret already decrypted).
type Tenant struct {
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
	// AllowedRedirectURIs is the exact-match allowlist of frontend callback URLs.
	AllowedRedirectURIs []string
	TicketTTL           time.Duration
	HTTPTimeout         time.Duration
}

// Client performs broker OIDC logins. Safe for concurrent use.
type Client struct {
	cipher     *security.Cipher
	allowed    map[string]struct{}
	ticketTTL  time.Duration
	httpClient *http.Client
	now        func() time.Time

	mu        sync.Mutex
	providers map[string]*oidc.Provider
}

func NewClient(cipher *security.Cipher, cfg Config) *Client {
	if cfg.TicketTTL <= 0 {
		cfg.TicketTTL = 10 * time.Minute
	}
	if cfg.HTTPTimeout <= 0 {
		cfg.HTTPTimeout = 10 * time.Second
	}
	allowed := make(map[string]struct{}, len(cfg.AllowedRedirectURIs))
	for _, uri := range cfg.AllowedRedirectURIs {
		allowed[uri] = struct{}{}
	}
	return &Client{
		cipher:     cipher,
		allowed:    allowed,
		ticketTTL:  cfg.TicketTTL,
		httpClient: &http.Client{Timeout: cfg.HTTPTimeout},
		now:        time.Now,
		providers:  make(map[string]*oidc.Provider),
	}
}

type loginTicket struct {
	TenantID    string `json:"tid"`
	State       string `json:"st"`
	Nonce       string `json:"nn"`
	Verifier    string `json:"cv"`
	RedirectURI string `json:"ru"`
	ExpiresAt   int64  `json:"exp"`
}

// Authorize builds the broker authorization URL and the login ticket the
// frontend must send back together with the code and state.
func (c *Client) Authorize(ctx context.Context, tenant Tenant, redirectURI string) (authURL, ticket string, err error) {
	if _, ok := c.allowed[redirectURI]; !ok {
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
// verified id_token (signature, issuer, audience, expiry and nonce).
func (c *Client) Exchange(ctx context.Context, tenant Tenant, code, state, ticket string) (*Identity, error) {
	t, err := c.openTicket(ticket)
	if err != nil {
		return nil, err
	}
	if t.TenantID != tenant.ID {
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

func (c *Client) oauthConfig(provider *oidc.Provider, tenant Tenant, redirectURI string) *oauth2.Config {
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
func (c *Client) provider(ctx context.Context, issuer string) (*oidc.Provider, error) {
	c.mu.Lock()
	p, ok := c.providers[issuer]
	c.mu.Unlock()
	if ok {
		return p, nil
	}

	// The provider keeps this context for later JWKS refreshes, so it must not
	// be the request context (which is cancelled when the request ends).
	discoveryCtx := oidc.ClientContext(context.WithoutCancel(ctx), c.httpClient)
	p, err := oidc.NewProvider(discoveryCtx, issuer)
	if err != nil {
		return nil, fmt.Errorf("oidc discovery for %s: %w", issuer, err)
	}

	c.mu.Lock()
	c.providers[issuer] = p
	c.mu.Unlock()
	return p, nil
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
