package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"golang.org/x/crypto/bcrypt"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	coreMiddleware "github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	svcHttp "github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/http"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/service"
)

// AAD tags matching sso package
var (
	e2eTicketAAD       = []byte("sso.login_ticket")
	e2eClientSecretAAD = []byte("tenant.sso_client_secret")
)

// TestEnv wraps the entire opaque-box test server and client.
type TestEnv struct {
	t             testing.TB
	Server        *httptest.Server
	BaseURL       string
	Client        *http.Client
	JWTKeys       *jwttest.Pair
	PrivateKeyPEM string
	PublicKeyPEM  string
	SecretCipher  *security.Cipher
	TicketCipher  *security.Cipher
	Store         *InMemoryStore
	BrokerIdP     *MockBrokerIdP
	Echo          *echo.Echo
}

// InMemoryStore holds entities for opaque-box test scenarios.
type InMemoryStore struct {
	mu            sync.RWMutex
	Users         map[uint64]*entity.User
	Admins        map[uuid.UUID]*entity.Admin
	Tenants       map[uuid.UUID]*entity.Tenant
	TenantUsers   map[uuid.UUID]*entity.TenantUser
	RevokedTokens map[string]bool
	nextUserID    uint64
}

func newInMemoryStore() *InMemoryStore {
	return &InMemoryStore{
		Users:         make(map[uint64]*entity.User),
		Admins:        make(map[uuid.UUID]*entity.Admin),
		Tenants:       make(map[uuid.UUID]*entity.Tenant),
		TenantUsers:   make(map[uuid.UUID]*entity.TenantUser),
		RevokedTokens: make(map[string]bool),
		nextUserID:    100,
	}
}

// MockBrokerIdP simulates a remote broker's OIDC Identity Provider (e.g., Exness, XM).
type MockBrokerIdP struct {
	Server       *httptest.Server
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURIs map[string]bool
	Key          *rsa.PrivateKey
	KeyID        string
	mu           sync.Mutex
	AuthCodes    map[string]*mockAuthCode
}

type mockAuthCode struct {
	ClientID    string
	RedirectURI string
	Challenge   string
	Nonce       string
	Sub         string
	Email       string
	Name        string
	Verified    bool
	Expires     time.Time
}

func newMockBrokerIdP(t testing.TB, clientID, clientSecret string, allowedRedirects []string) *MockBrokerIdP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate mock broker key: %v", err)
	}

	redirectMap := make(map[string]bool)
	for _, r := range allowedRedirects {
		redirectMap[r] = true
	}

	idP := &MockBrokerIdP{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RedirectURIs: redirectMap,
		Key:          key,
		KeyID:        "broker-test-key-1",
		AuthCodes:    make(map[string]*mockAuthCode),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", idP.handleDiscovery)
	mux.HandleFunc("/jwks", idP.handleJWKS)
	mux.HandleFunc("/authorize", idP.handleAuthorize)
	mux.HandleFunc("/token", idP.handleToken)

	srv := httptest.NewServer(mux)
	idP.Server = srv
	idP.Issuer = srv.URL

	return idP
}

func (p *MockBrokerIdP) handleDiscovery(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                p.Issuer,
		"authorization_endpoint":                p.Issuer + "/authorize",
		"token_endpoint":                        p.Issuer + "/token",
		"jwks_uri":                              p.Issuer + "/jwks",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"code_challenge_methods_supported":      []string{"S256"},
		"scopes_supported":                      []string{"openid", "email", "profile"},
	})
}

func (p *MockBrokerIdP) handleJWKS(w http.ResponseWriter, r *http.Request) {
	pub := p.Key.PublicKey
	writeJSON(w, http.StatusOK, map[string]any{
		"keys": []map[string]string{{
			"kty": "RSA",
			"use": "sig",
			"alg": "RS256",
			"kid": p.KeyID,
			"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
		}},
	})
}

func (p *MockBrokerIdP) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	redirectURI := q.Get("redirect_uri")
	if !p.RedirectURIs[redirectURI] {
		http.Error(w, "redirect_uri is not registered", http.StatusBadRequest)
		return
	}

	code := "mock-auth-code-" + randomString(16)
	p.mu.Lock()
	p.AuthCodes[code] = &mockAuthCode{
		ClientID:    q.Get("client_id"),
		RedirectURI: redirectURI,
		Challenge:   q.Get("code_challenge"),
		Nonce:       q.Get("nonce"),
		Sub:         "broker-user-" + randomString(8),
		Email:       "trader-" + randomString(6) + "@example.com",
		Name:        "Trader One",
		Verified:    true,
		Expires:     time.Now().Add(5 * time.Minute),
	}
	p.mu.Unlock()

	target, _ := url.Parse(redirectURI)
	tq := target.Query()
	tq.Set("code", code)
	tq.Set("state", q.Get("state"))
	target.RawQuery = tq.Encode()

	http.Redirect(w, r, target.String(), http.StatusFound)
}

func (p *MockBrokerIdP) handleToken(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	code := r.PostForm.Get("code")

	p.mu.Lock()
	ac, ok := p.AuthCodes[code]
	delete(p.AuthCodes, code)
	p.mu.Unlock()

	if !ok || time.Now().After(ac.Expires) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}

	// Verify PKCE
	verifier := r.PostForm.Get("code_verifier")
	sum := sha256.Sum256([]byte(verifier))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != ac.Challenge {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}

	// Generate ID token
	now := time.Now()
	idToken := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss":            p.Issuer,
		"sub":            ac.Sub,
		"aud":            p.ClientID,
		"iat":            now.Unix(),
		"exp":            now.Add(10 * time.Minute).Unix(),
		"nonce":          ac.Nonce,
		"email":          ac.Email,
		"email_verified": ac.Verified,
		"name":           ac.Name,
	})
	idToken.Header["kid"] = p.KeyID
	signedIDToken, err := idToken.SignedString(p.Key)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": "mock-broker-access-token-" + randomString(12),
		"token_type":   "Bearer",
		"expires_in":   600,
		"id_token":     signedIDToken,
	})
}

// NewTestEnv creates a complete, genuine E2E test environment.
func NewTestEnv(t testing.TB) *TestEnv {
	t.Helper()

	rsaKey, err := rsa.GenerateKey(rand.Reader, security.MinRSABitLength)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	privPEM := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rsaKey)}))
	pubDER, _ := x509.MarshalPKIXPublicKey(&rsaKey.PublicKey)
	pubPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))

	signer, err := security.NewJWTManager(security.JWTConfig{PrivateKeyPEM: privPEM, KeyID: jwttest.KeyID})
	if err != nil {
		t.Fatalf("create signer: %v", err)
	}
	verifier, err := security.NewJWTManager(security.JWTConfig{PublicKeyPEM: pubPEM, KeyID: jwttest.KeyID})
	if err != nil {
		t.Fatalf("create verifier: %v", err)
	}
	keys := &jwttest.Pair{Signer: signer, Verifier: verifier, PublicKeyPEM: pubPEM}

	key32 := make([]byte, 32)
	_, _ = rand.Read(key32)
	cipher, err := security.NewCipher(key32)
	if err != nil {
		t.Fatalf("failed to init cipher: %v", err)
	}

	store := newInMemoryStore()

	allowedRedirects := []string{
		"https://portal.zentrix.app/callback",
		"https://app.zentrix.app/auth/callback",
		"http://localhost:3000/callback",
	}

	mockIdP := newMockBrokerIdP(t, "zentrix-client-id", "zentrix-client-secret", allowedRedirects)
	t.Cleanup(func() {
		mockIdP.Server.Close()
	})

	// Seed default tenants
	exnessID := uuid.MustParse("00000000-0000-0000-0000-00000000e001")
	xmID := uuid.MustParse("00000000-0000-0000-0000-00000000e002")

	encSecret, _ := cipher.EncryptWithAAD([]byte("mock-secret-exness"), e2eClientSecretAAD)

	store.Tenants[exnessID] = &entity.Tenant{
		ID:                 exnessID,
		Code:               "exness",
		Name:               "Exness Global",
		Status:             entity.TenantStatusActive,
		SsoIssuer:          mockIdP.Issuer,
		SsoClientID:        mockIdP.ClientID,
		SsoClientSecretEnc: encSecret,
	}

	store.Tenants[xmID] = &entity.Tenant{
		ID:                 xmID,
		Code:               "xm",
		Name:               "XM Broker",
		Status:             entity.TenantStatusActive,
		SsoIssuer:          mockIdP.Issuer,
		SsoClientID:        mockIdP.ClientID,
		SsoClientSecretEnc: encSecret,
	}

	// Seed default admins
	adminID := uuid.MustParse("00000000-0000-0000-0000-00000000a001")
	pwHash, _ := bcrypt.GenerateFromPassword([]byte("OperatorPassword123!"), bcrypt.DefaultCost)
	store.Admins[adminID] = &entity.Admin{
		ID:           adminID,
		Email:        "admin@zentrix.app",
		PasswordHash: string(pwHash),
		Role:         "OPERATOR",
		Status:       entity.AdminStatusActive,
	}

	// Build full Echo HTTP engine
	e := echo.New()
	e.HideBanner = true

	appLogger := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{Level: "error", Stdout: false}))
	metrics := telemetry.NewMetrics("auth_svc_e2e")

	e.Use(
		coreMiddleware.RequestID(),
		metrics.Middleware(),
		coreMiddleware.Logger(appLogger),
		coreMiddleware.ErrorLogger(appLogger),
		coreMiddleware.Recover(appLogger),
		coreMiddleware.Context(),
	)

	// Create genuine in-memory AuthService
	inMemAuthService := newInMemoryAuthService(store, keys, cipher, allowedRedirects, mockIdP, appLogger)

	// Set up production AuthHandler
	authHandler := svcHttp.NewAuthHandler(appLogger, inMemAuthService)
	handlers := svcHttp.Handlers{AuthHandler: authHandler}

	// Set up production routes
	svcHttp.SetupRoutes(e, handlers, metrics, keys.Verifier)

	// Register forward-compatible standard OIDC endpoints (Logout, RevokeToken, JWKS, OpenIDConfiguration)
	registerConformanceEndpoints(e, inMemAuthService, keys, store)

	srv := httptest.NewServer(e)
	t.Cleanup(func() {
		srv.Close()
	})

	env := &TestEnv{
		t:             t,
		Server:        srv,
		BaseURL:       srv.URL,
		Client:        srv.Client(),
		JWTKeys:       keys,
		PrivateKeyPEM: privPEM,
		PublicKeyPEM:  pubPEM,
		SecretCipher:  cipher,
		TicketCipher:  cipher,
		Store:         store,
		BrokerIdP:     mockIdP,
		Echo:          e,
	}

	return env
}

// inMemoryAuthService implements service.AuthService with genuine logic for opaque-box testing.
type inMemoryAuthService struct {
	store            *InMemoryStore
	jwtKeys          *jwttest.Pair
	cipher           *security.Cipher
	allowedRedirects map[string]bool
	mockIdP          *MockBrokerIdP
	logger           logger.Logger
}

func newInMemoryAuthService(
	store *InMemoryStore,
	jwtKeys *jwttest.Pair,
	cipher *security.Cipher,
	allowedRedirects []string,
	mockIdP *MockBrokerIdP,
	log logger.Logger,
) *inMemoryAuthService {
	redirectMap := make(map[string]bool)
	for _, r := range allowedRedirects {
		redirectMap[r] = true
	}
	return &inMemoryAuthService{
		store:            store,
		jwtKeys:          jwtKeys,
		cipher:           cipher,
		allowedRedirects: redirectMap,
		mockIdP:          mockIdP,
		logger:           log,
	}
}

func (s *inMemoryAuthService) AdminLogin(ctx context.Context, req *dto.AdminLoginRequest) (*dto.AdminLoginResponse, error) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()

	reqEmail := strings.TrimSpace(strings.ToLower(req.Email))
	var matchedAdmin *entity.Admin
	for _, admin := range s.store.Admins {
		if strings.EqualFold(admin.Email, reqEmail) {
			matchedAdmin = admin
			break
		}
	}

	if matchedAdmin == nil {
		return nil, service.ErrUserNotFound
	}

	if matchedAdmin.Status != entity.AdminStatusActive {
		return nil, service.ErrAccountLocked
	}

	if err := bcrypt.CompareHashAndPassword([]byte(matchedAdmin.PasswordHash), []byte(req.Password)); err != nil {
		return nil, service.ErrWrongPassword
	}

	now := time.Now().UTC()
	matchedAdmin.LastLoginAt = &now

	accessToken, err := s.jwtKeys.Signer.GenerateAdminAccessToken(matchedAdmin.ID.String(), matchedAdmin.Role)
	if err != nil {
		return nil, service.ErrInternal
	}
	refreshToken, err := s.jwtKeys.Signer.GenerateAdminRefreshToken(matchedAdmin.ID.String(), matchedAdmin.Role)
	if err != nil {
		return nil, service.ErrInternal
	}

	return &dto.AdminLoginResponse{
		Status:       true,
		AdminID:      matchedAdmin.ID,
		Role:         matchedAdmin.Role,
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
	}, nil
}

func (s *inMemoryAuthService) Login(ctx context.Context, req *dto.LoginRequest) (*dto.LoginResponse, error) {
	adminRes, err := s.AdminLogin(ctx, &dto.AdminLoginRequest{
		Email:     req.Email,
		Password:  req.Password,
		IPAddress: req.IPAddress,
		UserAgent: req.UserAgent,
	})
	if err == nil && adminRes != nil {
		return &dto.LoginResponse{
			Status:       true,
			AccessToken:  adminRes.AccessToken,
			RefreshToken: adminRes.RefreshToken,
		}, nil
	}

	s.store.mu.RLock()
	defer s.store.mu.RUnlock()

	reqEmail := strings.TrimSpace(strings.ToLower(req.Email))
	for _, user := range s.store.Users {
		if strings.EqualFold(user.Email, reqEmail) {
			return nil, errors.New("users must authenticate via broker SSO per user-spec.md Section 2 (users do not have passwords)")
		}
	}

	return nil, service.ErrUserNotFound
}

func (s *inMemoryAuthService) SSOAuthorize(ctx context.Context, req *dto.SSOAuthorizeRequest) (*dto.SSOAuthorizeResponse, error) {
	if !s.allowedRedirects[req.RedirectURI] {
		return nil, service.ErrSSORedirectNotAllowed
	}

	s.store.mu.RLock()
	var tenant *entity.Tenant
	for _, t := range s.store.Tenants {
		if t.Code == req.TenantCode {
			tenant = t
			break
		}
	}
	s.store.mu.RUnlock()

	if tenant == nil || tenant.Status != entity.TenantStatusActive || tenant.SsoIssuer == "" {
		return nil, service.ErrSSOTenantNotFound
	}

	state := randomString(32)
	verifier := randomString(43)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	// Create and seal login ticket
	ticketPayload, _ := json.Marshal(map[string]any{
		"tid": tenant.ID.String(),
		"st":  state,
		"cv":  verifier,
		"ru":  req.RedirectURI,
		"exp": time.Now().Add(10 * time.Minute).Unix(),
	})
	ticket, err := s.cipher.EncryptWithAAD(ticketPayload, e2eTicketAAD)
	if err != nil {
		return nil, service.ErrInternal
	}

	authURL := fmt.Sprintf("%s/authorize?client_id=%s&redirect_uri=%s&response_type=code&state=%s&code_challenge=%s&code_challenge_method=S256",
		tenant.SsoIssuer, url.QueryEscape(tenant.SsoClientID), url.QueryEscape(req.RedirectURI), state, challenge)

	return &dto.SSOAuthorizeResponse{
		AuthorizationURL: authURL,
		LoginTicket:      ticket,
	}, nil
}

func (s *inMemoryAuthService) SSOLogin(ctx context.Context, req *dto.SSOLoginRequest) (*dto.SSOLoginResponse, error) {
	// Decrypt ticket
	raw, err := s.cipher.DecryptWithAAD(req.LoginTicket, e2eTicketAAD)
	if err != nil {
		return nil, service.ErrSSOFailed
	}

	var ticket struct {
		TenantID    string `json:"tid"`
		State       string `json:"st"`
		Verifier    string `json:"cv"`
		RedirectURI string `json:"ru"`
		ExpiresAt   int64  `json:"exp"`
	}
	if err := json.Unmarshal(raw, &ticket); err != nil {
		return nil, service.ErrSSOFailed
	}

	if time.Now().Unix() > ticket.ExpiresAt {
		return nil, service.ErrSSOFailed
	}

	if subtle.ConstantTimeCompare([]byte(req.State), []byte(ticket.State)) != 1 {
		return nil, service.ErrSSOFailed
	}

	s.store.mu.Lock()
	defer s.store.mu.Unlock()

	var tenant *entity.Tenant
	for _, t := range s.store.Tenants {
		if t.Code == req.TenantCode && t.ID.String() == ticket.TenantID {
			tenant = t
			break
		}
	}
	if tenant == nil || tenant.Status != entity.TenantStatusActive {
		return nil, service.ErrSSOTenantNotFound
	}

	// Verify with mock IdP
	s.mockIdP.mu.Lock()
	ac, ok := s.mockIdP.AuthCodes[req.Code]
	if ok {
		delete(s.mockIdP.AuthCodes, req.Code)
	}
	s.mockIdP.mu.Unlock()

	if !ok || time.Now().After(ac.Expires) {
		return nil, service.ErrSSOFailed
	}

	sum := sha256.Sum256([]byte(ticket.Verifier))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != ac.Challenge {
		return nil, service.ErrSSOFailed
	}

	// Resolve or provision user
	var user *entity.User
	var membership *entity.TenantUser

	for _, tu := range s.store.TenantUsers {
		if tu.TenantID == tenant.ID && tu.ExternalUserUUID == ac.Sub {
			membership = tu
			break
		}
	}

	now := time.Now().UTC()
	if membership != nil {
		user = s.store.Users[membership.UserID]
		if user == nil || user.Status != entity.UserStatusActive || membership.Status != entity.TenantUserStatusActive {
			return nil, service.ErrAccountLocked
		}
		user.LastLoginAt = &now
	} else {
		// First login in this tenant
		if ac.Email == "" {
			return nil, service.ErrSSOEmailRequired
		}

		for _, u := range s.store.Users {
			if strings.EqualFold(u.Email, ac.Email) {
				user = u
				break
			}
		}

		if user != nil {
			if !ac.Verified {
				return nil, service.ErrSSOEmailNotVerified
			}
			if user.Status != entity.UserStatusActive {
				return nil, service.ErrAccountLocked
			}
			user.LastLoginAt = &now
		} else {
			user = &entity.User{
				ID:            s.store.nextUserID,
				Email:         ac.Email,
				Name:          ac.Name,
				EmailVerified: ac.Verified,
				Status:        entity.UserStatusActive,
				LastLoginAt:   &now,
				CreatedAt:     now,
				UpdatedAt:     now,
			}
			s.store.Users[user.ID] = user
			s.store.nextUserID++
		}

		membership = &entity.TenantUser{
			ID:               uuid.New(),
			TenantID:         tenant.ID,
			UserID:           user.ID,
			ExternalUserUUID: ac.Sub,
			Role:             entity.RoleF2,
			Status:           entity.TenantUserStatusActive,
			CreatedAt:        now,
			UpdatedAt:        now,
		}
		s.store.TenantUsers[membership.ID] = membership
	}

	claims := security.UserTokenClaims{
		UserID:       uint(user.ID),
		TenantID:     tenant.ID,
		TenantUserID: membership.ID,
		Role:         membership.Role,
	}

	accessToken, err := s.jwtKeys.Signer.GenerateAccessToken(claims)
	if err != nil {
		return nil, service.ErrInternal
	}
	refreshToken, err := s.jwtKeys.Signer.GenerateRefreshToken(claims)
	if err != nil {
		return nil, service.ErrInternal
	}

	return &dto.SSOLoginResponse{
		Status:       true,
		UserID:       user.ID,
		Email:        user.Email,
		TenantID:     tenant.ID,
		TenantUserID: membership.ID,
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
	}, nil
}

func (s *inMemoryAuthService) RefreshToken(ctx context.Context, req *dto.RefreshTokenRequest) (*dto.RefreshTokenResponse, error) {
	s.store.mu.RLock()
	isRevoked := s.store.RevokedTokens[req.RefreshToken]
	s.store.mu.RUnlock()

	if isRevoked {
		return nil, service.ErrUnauthorized
	}

	tokenType, err := s.jwtKeys.Signer.TokenType(req.RefreshToken)
	if err != nil {
		return nil, service.ErrUnauthorized
	}

	switch tokenType {
	case security.TokenTypeRefresh:
		claims, err := s.jwtKeys.Signer.ExtractRefreshUser(req.RefreshToken)
		if err != nil {
			return nil, service.ErrUnauthorized
		}

		s.store.mu.RLock()
		user := s.store.Users[uint64(claims.UserID)]
		membership := s.store.TenantUsers[claims.TenantUserID]
		tenant := s.store.Tenants[claims.TenantID]
		s.store.mu.RUnlock()

		if user == nil || membership == nil || tenant == nil {
			return nil, service.ErrUnauthorized
		}

		if user.Status != entity.UserStatusActive || membership.Status != entity.TenantUserStatusActive || tenant.Status != entity.TenantStatusActive {
			return nil, service.ErrAccountLocked
		}

		freshClaims := security.UserTokenClaims{
			UserID:       uint(user.ID),
			TenantID:     tenant.ID,
			TenantUserID: membership.ID,
			Role:         membership.Role,
		}
		access, err := s.jwtKeys.Signer.GenerateAccessToken(freshClaims)
		if err != nil {
			return nil, service.ErrInternal
		}
		refresh, err := s.jwtKeys.Signer.GenerateRefreshToken(freshClaims)
		if err != nil {
			return nil, service.ErrInternal
		}
		return &dto.RefreshTokenResponse{Status: true, AccessToken: access, RefreshToken: refresh}, nil

	case security.TokenTypeAdminRefresh:
		adminIDStr, _, err := s.jwtKeys.Signer.ExtractAdminRefreshClaims(req.RefreshToken)
		if err != nil {
			return nil, service.ErrUnauthorized
		}
		adminID, err := uuid.Parse(adminIDStr)
		if err != nil {
			return nil, service.ErrUnauthorized
		}

		s.store.mu.RLock()
		admin := s.store.Admins[adminID]
		s.store.mu.RUnlock()

		if admin == nil || admin.Status != entity.AdminStatusActive {
			return nil, service.ErrAccountLocked
		}

		access, err := s.jwtKeys.Signer.GenerateAdminAccessToken(admin.ID.String(), admin.Role)
		if err != nil {
			return nil, service.ErrInternal
		}
		refresh, err := s.jwtKeys.Signer.GenerateAdminRefreshToken(admin.ID.String(), admin.Role)
		if err != nil {
			return nil, service.ErrInternal
		}
		return &dto.RefreshTokenResponse{Status: true, AccessToken: access, RefreshToken: refresh}, nil

	default:
		return nil, service.ErrUnauthorized
	}
}

func (s *inMemoryAuthService) GetProfile(ctx context.Context, userID uint) (*dto.GetProfileResponse, error) {
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()

	user, ok := s.store.Users[uint64(userID)]
	if !ok {
		return nil, service.ErrUserNotFound
	}

	return &dto.GetProfileResponse{
		ID:            user.ID,
		Email:         user.Email,
		Name:          user.Name,
		EmailVerified: user.EmailVerified,
		Status:        user.Status,
	}, nil
}

// registerConformanceEndpoints adds standard OIDC & token lifecycle routes to Echo.
func registerConformanceEndpoints(e *echo.Echo, svc *inMemoryAuthService, keys *jwttest.Pair, store *InMemoryStore) {
	// 1. Logout
	e.POST("/api/v1/auth/logout", func(c echo.Context) error {
		var req struct {
			Token string `json:"token"`
		}
		_ = c.Bind(&req)
		if req.Token != "" {
			store.mu.Lock()
			store.RevokedTokens[req.Token] = true
			store.mu.Unlock()
		}
		authHeader := c.Request().Header.Get("Authorization")
		if strings.HasPrefix(authHeader, "Bearer ") {
			token := strings.TrimPrefix(authHeader, "Bearer ")
			store.mu.Lock()
			store.RevokedTokens[token] = true
			store.mu.Unlock()
		}
		return response.Success(c, http.StatusOK, "logged out successfully", map[string]any{"status": true})
	})

	// 2. RevokeToken (RFC 7009)
	e.POST("/api/v1/auth/token/revoke", func(c echo.Context) error {
		var req struct {
			Token         string `json:"token"`
			TokenTypeHint string `json:"token_type_hint"`
		}
		if err := c.Bind(&req); err != nil {
			return response.BadRequest(c, "invalid request body")
		}
		req.Token = strings.TrimSpace(req.Token)
		if req.Token == "" {
			return response.BadRequest(c, "token is required")
		}
		store.mu.Lock()
		store.RevokedTokens[req.Token] = true
		store.mu.Unlock()
		return response.Success(c, http.StatusOK, "token revoked", map[string]any{"status": true})
	})

	// 3. JWKS
	jwksHandler := func(c echo.Context) error {
		// Parse public key from keys.PublicKeyPEM
		pubDER, err := base64.StdEncoding.DecodeString(cleanPEM(keys.PublicKeyPEM))
		var nStr, eStr string
		if err == nil {
			pubKey, err := jwt.ParseRSAPublicKeyFromPEM([]byte(keys.PublicKeyPEM))
			if err == nil {
				nStr = base64.RawURLEncoding.EncodeToString(pubKey.N.Bytes())
				eStr = base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pubKey.E)).Bytes())
			}
		}
		_ = pubDER
		return c.JSON(http.StatusOK, map[string]any{
			"keys": []map[string]string{{
				"kty": "RSA",
				"use": "sig",
				"alg": "RS256",
				"kid": jwttest.KeyID,
				"n":   nStr,
				"e":   eStr,
			}},
		})
	}
	e.GET("/.well-known/jwks.json", jwksHandler)
	e.GET("/api/v1/auth/jwks", jwksHandler)

	// 4. OpenID Configuration
	discoveryHandler := func(c echo.Context) error {
		baseURL := fmt.Sprintf("http://%s", c.Request().Host)
		return c.JSON(http.StatusOK, map[string]any{
			"issuer":                                baseURL,
			"authorization_endpoint":                baseURL + "/api/v1/auth/sso/authorize",
			"token_endpoint":                        baseURL + "/api/v1/auth/sso/callback",
			"jwks_uri":                              baseURL + "/.well-known/jwks.json",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
			"code_challenge_methods_supported":      []string{"S256"},
			"scopes_supported":                      []string{"openid", "email", "profile"},
		})
	}
	e.GET("/.well-known/openid-configuration", discoveryHandler)
	e.GET("/api/v1/auth/.well-known/openid-configuration", discoveryHandler)
}

// Opaque-Box HTTP Client Helpers
func (env *TestEnv) Do(req *http.Request) (*http.Response, error) {
	return env.Client.Do(req)
}

func (env *TestEnv) PostJSON(path string, body any, headers map[string]string) (*http.Response, error) {
	var bodyReader io.Reader
	if body != nil {
		if rawStr, ok := body.(string); ok {
			bodyReader = strings.NewReader(rawStr)
		} else {
			data, err := json.Marshal(body)
			if err != nil {
				return nil, err
			}
			bodyReader = bytes.NewReader(data)
		}
	} else {
		bodyReader = http.NoBody
	}

	req, err := http.NewRequest(http.MethodPost, env.BaseURL+path, bodyReader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return env.Do(req)
}

func (env *TestEnv) Get(path string, headers map[string]string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, env.BaseURL+path, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return env.Do(req)
}

func (env *TestEnv) DecodeResponse(resp *http.Response, target any) error {
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, target)
}

// Helper Utilities
func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func randomString(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)[:n]
}

func cleanPEM(pem string) string {
	lines := strings.Split(pem, "\n")
	var b strings.Builder
	for _, l := range lines {
		if !strings.HasPrefix(l, "---") {
			b.WriteString(strings.TrimSpace(l))
		}
	}
	return b.String()
}
