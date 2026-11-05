package e2e

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"golang.org/x/crypto/bcrypt"
)

// Tier 3: Cross-Feature Pairwise Interactions & Multi-Step Integration Chains

// ---------------------------------------------------------------------------
// Combination 1: Admin Login -> Token Refresh -> Logout
// ---------------------------------------------------------------------------
func TestTier3_Combination_AdminLogin_Refresh_Logout(t *testing.T) {
	env := NewTestEnv(t)

	// 1. Seed active admin
	adminEmail := "operator-flow@zentrix.app"
	adminPass := "OperatorSecretPass123!"
	h, _ := bcrypt.GenerateFromPassword([]byte(adminPass), bcrypt.DefaultCost)
	adminID := uuid.New()
	env.Store.Admins[adminID] = &entity.Admin{
		ID:           adminID,
		Email:        adminEmail,
		PasswordHash: string(h),
		Role:         "OPERATOR",
		Status:       entity.AdminStatusActive,
	}

	// Step 1: Admin Login
	loginResp, err := env.PostJSON("/api/v1/auth/admin/login", dto.AdminLoginRequest{
		Email:    adminEmail,
		Password: adminPass,
	}, nil)
	if err != nil || loginResp.StatusCode != http.StatusOK {
		t.Fatalf("admin login failed: %v, status %d", err, loginResp.StatusCode)
	}
	var loginResult response.ResponseModel
	_ = env.DecodeResponse(loginResp, &loginResult)
	loginData := loginResult.Data.(map[string]any)
	accessToken := loginData["access_token"].(string)
	refreshToken := loginData["refresh_token"].(string)

	if accessToken == "" || refreshToken == "" {
		t.Fatalf("expected access and refresh tokens, got: %v", loginData)
	}

	// Step 2: Refresh Admin Token Pair
	refreshResp, err := env.PostJSON("/api/v1/auth/token/refresh", dto.RefreshTokenRequest{
		RefreshToken: refreshToken,
	}, nil)
	if err != nil || refreshResp.StatusCode != http.StatusOK {
		t.Fatalf("token refresh failed: %v, status %d", err, refreshResp.StatusCode)
	}
	var refreshResult response.ResponseModel
	_ = env.DecodeResponse(refreshResp, &refreshResult)
	refreshData := refreshResult.Data.(map[string]any)
	freshAccess := refreshData["access_token"].(string)
	freshRefresh := refreshData["refresh_token"].(string)

	if freshAccess == "" || freshRefresh == "" {
		t.Fatalf("expected fresh tokens, got: %v", refreshData)
	}

	// Step 3: Admin Logout with access token
	logoutResp, err := env.PostJSON("/api/v1/auth/logout", map[string]string{"token": freshRefresh}, map[string]string{
		"Authorization": "Bearer " + freshAccess,
	})
	if err != nil || logoutResp.StatusCode != http.StatusOK {
		t.Fatalf("logout failed: %v, status %d", err, logoutResp.StatusCode)
	}

	// Step 4: Verify refreshed token cannot be used again after logout
	postLogoutRefresh, err := env.PostJSON("/api/v1/auth/token/refresh", dto.RefreshTokenRequest{
		RefreshToken: freshRefresh,
	}, nil)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	if postLogoutRefresh.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized after logout, got %d", postLogoutRefresh.StatusCode)
	}
}

// ---------------------------------------------------------------------------
// Combination 2: SSO Authorize -> Broker Callback -> Profile Inspection
// ---------------------------------------------------------------------------
func TestTier3_Combination_SSOAuthorize_Callback_Profile(t *testing.T) {
	env := NewTestEnv(t)
	redirectURI := "https://portal.zentrix.app/callback"

	// Step 1: Start SSO Authorize
	authResp, err := env.PostJSON("/api/v1/auth/sso/authorize", dto.SSOAuthorizeRequest{
		TenantCode:  "exness",
		RedirectURI: redirectURI,
	}, nil)
	if err != nil || authResp.StatusCode != http.StatusOK {
		t.Fatalf("authorize failed: %v", err)
	}
	var authRes response.ResponseModel
	_ = env.DecodeResponse(authResp, &authRes)
	authData := authRes.Data.(map[string]any)
	ticket := authData["login_ticket"].(string)
	parsedURL, _ := url.Parse(authData["authorization_url"].(string))
	state := parsedURL.Query().Get("state")
	challenge := parsedURL.Query().Get("code_challenge")

	// Step 2: Broker IdP issues code
	code := "pairwise-sso-code-1"
	env.BrokerIdP.mu.Lock()
	env.BrokerIdP.AuthCodes[code] = &mockAuthCode{
		ClientID:    env.BrokerIdP.ClientID,
		RedirectURI: redirectURI,
		Challenge:   challenge,
		Nonce:       "nonce-pair-1",
		Sub:         "pairwise-user-sub-1",
		Email:       "pairwise-trader@domain.com",
		Name:        "Pairwise Trader",
		Verified:    true,
		Expires:     time.Now().Add(5 * time.Minute),
	}
	env.BrokerIdP.mu.Unlock()

	// Step 3: Complete SSO Callback
	callbackResp, err := env.PostJSON("/api/v1/auth/sso/callback", dto.SSOLoginRequest{
		TenantCode:  "exness",
		Code:        code,
		State:       state,
		LoginTicket: ticket,
	}, nil)
	if err != nil || callbackResp.StatusCode != http.StatusOK {
		t.Fatalf("callback failed: %v, status %d", err, callbackResp.StatusCode)
	}
	var callbackRes response.ResponseModel
	_ = env.DecodeResponse(callbackResp, &callbackRes)
	callbackData := callbackRes.Data.(map[string]any)
	userAccessToken := callbackData["access_token"].(string)

	// Step 4: Access Protected Profile endpoint (/api/v1/auth/me)
	profileResp, err := env.Get("/api/v1/auth/me", map[string]string{
		"Authorization": "Bearer " + userAccessToken,
	})
	if err != nil || profileResp.StatusCode != http.StatusOK {
		t.Fatalf("profile fetch failed: %v, status %d", err, profileResp.StatusCode)
	}
	var profileRes response.ResponseModel
	_ = env.DecodeResponse(profileResp, &profileRes)
	profileData := profileRes.Data.(map[string]any)
	if profileData["email"] != "pairwise-trader@domain.com" || profileData["name"] != "Pairwise Trader" {
		t.Fatalf("unexpected profile data: %v", profileData)
	}
}

// ---------------------------------------------------------------------------
// Combination 3: Admin Login -> Lock Account -> Refresh Rejection
// ---------------------------------------------------------------------------
func TestTier3_Combination_AdminLogin_LockAccount_RefreshRejection(t *testing.T) {
	env := NewTestEnv(t)

	// 1. Seed admin
	adminEmail := "lock-test-admin@zentrix.app"
	adminPass := "LockPass123!"
	h, _ := bcrypt.GenerateFromPassword([]byte(adminPass), bcrypt.DefaultCost)
	adminID := uuid.New()
	env.Store.Admins[adminID] = &entity.Admin{
		ID:           adminID,
		Email:        adminEmail,
		PasswordHash: string(h),
		Role:         "OPERATOR",
		Status:       entity.AdminStatusActive,
	}

	// Step 1: Admin logs in successfully
	loginResp, err := env.PostJSON("/api/v1/auth/admin/login", dto.AdminLoginRequest{
		Email:    adminEmail,
		Password: adminPass,
	}, nil)
	if err != nil || loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login failed: %v", err)
	}
	var loginRes response.ResponseModel
	_ = env.DecodeResponse(loginResp, &loginRes)
	refreshToken := loginRes.Data.(map[string]any)["refresh_token"].(string)

	// Step 2: Lock the administrator account in persistence
	env.Store.mu.Lock()
	env.Store.Admins[adminID].Status = "LOCKED"
	env.Store.mu.Unlock()

	// Step 3: Attempt token refresh with locked account
	refreshResp, err := env.PostJSON("/api/v1/auth/token/refresh", dto.RefreshTokenRequest{
		RefreshToken: refreshToken,
	}, nil)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	if refreshResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for locked admin refresh, got %d", refreshResp.StatusCode)
	}
}

// ---------------------------------------------------------------------------
// Combination 4: Authorize -> Callback -> Token Refresh -> Profile Access
// ---------------------------------------------------------------------------
func TestTier3_Combination_SSO_Refresh_Profile(t *testing.T) {
	env := NewTestEnv(t)
	redirectURI := "https://portal.zentrix.app/callback"

	// Authorize
	authResp, _ := env.PostJSON("/api/v1/auth/sso/authorize", dto.SSOAuthorizeRequest{
		TenantCode:  "exness",
		RedirectURI: redirectURI,
	}, nil)
	var authRes response.ResponseModel
	_ = env.DecodeResponse(authResp, &authRes)
	authData := authRes.Data.(map[string]any)
	ticket := authData["login_ticket"].(string)
	parsedURL, _ := url.Parse(authData["authorization_url"].(string))

	// Mock Code
	code := "code-sso-refresh-chain"
	env.BrokerIdP.mu.Lock()
	env.BrokerIdP.AuthCodes[code] = &mockAuthCode{
		ClientID:    env.BrokerIdP.ClientID,
		RedirectURI: redirectURI,
		Challenge:   parsedURL.Query().Get("code_challenge"),
		Nonce:       "nonce-chain",
		Sub:         "sub-chain-user-1",
		Email:       "chain-user@domain.com",
		Name:        "Chain User",
		Verified:    true,
		Expires:     time.Now().Add(5 * time.Minute),
	}
	env.BrokerIdP.mu.Unlock()

	// Callback
	cbResp, _ := env.PostJSON("/api/v1/auth/sso/callback", dto.SSOLoginRequest{
		TenantCode:  "exness",
		Code:        code,
		State:       parsedURL.Query().Get("state"),
		LoginTicket: ticket,
	}, nil)
	var cbRes response.ResponseModel
	_ = env.DecodeResponse(cbResp, &cbRes)
	cbData := cbRes.Data.(map[string]any)
	userRefresh := cbData["refresh_token"].(string)

	// Refresh
	refResp, err := env.PostJSON("/api/v1/auth/token/refresh", dto.RefreshTokenRequest{
		RefreshToken: userRefresh,
	}, nil)
	if err != nil || refResp.StatusCode != http.StatusOK {
		t.Fatalf("refresh failed: %v", err)
	}
	var refRes response.ResponseModel
	_ = env.DecodeResponse(refResp, &refRes)
	freshAccess := refRes.Data.(map[string]any)["access_token"].(string)

	// Profile with new access token
	profResp, err := env.Get("/api/v1/auth/me", map[string]string{
		"Authorization": "Bearer " + freshAccess,
	})
	if err != nil || profResp.StatusCode != http.StatusOK {
		t.Fatalf("profile fetch failed: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Combination 5: Cross-Broker Account Linking (Tenant A -> Tenant B)
// ---------------------------------------------------------------------------
func TestTier3_Combination_CrossBrokerAccountLinking(t *testing.T) {
	env := NewTestEnv(t)
	redirectURI := "https://portal.zentrix.app/callback"
	sharedEmail := "cross-trader@domain.com"

	// Step 1: Login through Tenant A ("exness")
	authRespA, _ := env.PostJSON("/api/v1/auth/sso/authorize", dto.SSOAuthorizeRequest{
		TenantCode:  "exness",
		RedirectURI: redirectURI,
	}, nil)
	var authResA response.ResponseModel
	_ = env.DecodeResponse(authRespA, &authResA)
	ticketA := authResA.Data.(map[string]any)["login_ticket"].(string)
	urlA, _ := url.Parse(authResA.Data.(map[string]any)["authorization_url"].(string))

	codeA := "code-tenant-a"
	env.BrokerIdP.mu.Lock()
	env.BrokerIdP.AuthCodes[codeA] = &mockAuthCode{
		ClientID:    env.BrokerIdP.ClientID,
		RedirectURI: redirectURI,
		Challenge:   urlA.Query().Get("code_challenge"),
		Nonce:       "nonce-a",
		Sub:         "exness-sub-001",
		Email:       sharedEmail,
		Name:        "Cross Trader",
		Verified:    true,
		Expires:     time.Now().Add(5 * time.Minute),
	}
	env.BrokerIdP.mu.Unlock()

	cbRespA, _ := env.PostJSON("/api/v1/auth/sso/callback", dto.SSOLoginRequest{
		TenantCode:  "exness",
		Code:        codeA,
		State:       urlA.Query().Get("state"),
		LoginTicket: ticketA,
	}, nil)
	var cbResA response.ResponseModel
	_ = env.DecodeResponse(cbRespA, &cbResA)
	userIDA := uint64(cbResA.Data.(map[string]any)["user_id"].(float64))

	// Step 2: Login through Tenant B ("xm") with same verified email
	authRespB, _ := env.PostJSON("/api/v1/auth/sso/authorize", dto.SSOAuthorizeRequest{
		TenantCode:  "xm",
		RedirectURI: redirectURI,
	}, nil)
	var authResB response.ResponseModel
	_ = env.DecodeResponse(authRespB, &authResB)
	ticketB := authResB.Data.(map[string]any)["login_ticket"].(string)
	urlB, _ := url.Parse(authResB.Data.(map[string]any)["authorization_url"].(string))

	codeB := "code-tenant-b"
	env.BrokerIdP.mu.Lock()
	env.BrokerIdP.AuthCodes[codeB] = &mockAuthCode{
		ClientID:    env.BrokerIdP.ClientID,
		RedirectURI: redirectURI,
		Challenge:   urlB.Query().Get("code_challenge"),
		Nonce:       "nonce-b",
		Sub:         "xm-sub-002", // different broker-side external UUID
		Email:       sharedEmail,
		Name:        "Cross Trader",
		Verified:    true,
		Expires:     time.Now().Add(5 * time.Minute),
	}
	env.BrokerIdP.mu.Unlock()

	cbRespB, _ := env.PostJSON("/api/v1/auth/sso/callback", dto.SSOLoginRequest{
		TenantCode:  "xm",
		Code:        codeB,
		State:       urlB.Query().Get("state"),
		LoginTicket: ticketB,
	}, nil)
	var cbResB response.ResponseModel
	_ = env.DecodeResponse(cbRespB, &cbResB)
	userIDB := uint64(cbResB.Data.(map[string]any)["user_id"].(float64))

	// Step 3: Verify the User entity ID is IDENTICAL across both brokers
	if userIDA != userIDB {
		t.Fatalf("expected identical user_id across both broker logins for shared email: %d vs %d", userIDA, userIDB)
	}
}

// ---------------------------------------------------------------------------
// Combination 6: Revoke Token -> Refresh Attempt Fails
// ---------------------------------------------------------------------------
func TestTier3_Combination_RevokeToken_RefreshFails(t *testing.T) {
	env := NewTestEnv(t)

	// Seed admin
	adminID := uuid.New()
	adminRefresh, _ := env.JWTKeys.Signer.GenerateAdminRefreshToken(adminID.String(), "OPERATOR")
	env.Store.Admins[adminID] = &entity.Admin{
		ID:     adminID,
		Email:  "revoke-flow@zentrix.app",
		Role:   "OPERATOR",
		Status: entity.AdminStatusActive,
	}

	// 1. Revoke the refresh token
	revResp, err := env.PostJSON("/api/v1/auth/token/revoke", map[string]string{
		"token":           adminRefresh,
		"token_type_hint": "refresh_token",
	}, nil)
	if err != nil || revResp.StatusCode != http.StatusOK {
		t.Fatalf("revocation failed: %v", err)
	}

	// 2. Attempt refresh with the revoked token
	refResp, err := env.PostJSON("/api/v1/auth/token/refresh", dto.RefreshTokenRequest{
		RefreshToken: adminRefresh,
	}, nil)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	if refResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized for revoked token refresh, got %d", refResp.StatusCode)
	}
}

// ---------------------------------------------------------------------------
// Combination 7: Logout -> Refresh Attempt Fails
// ---------------------------------------------------------------------------
func TestTier3_Combination_Logout_RefreshFails(t *testing.T) {
	env := NewTestEnv(t)

	adminID := uuid.New()
	adminRefresh, _ := env.JWTKeys.Signer.GenerateAdminRefreshToken(adminID.String(), "OPERATOR")
	env.Store.Admins[adminID] = &entity.Admin{
		ID:     adminID,
		Email:  "logout-flow@zentrix.app",
		Role:   "OPERATOR",
		Status: entity.AdminStatusActive,
	}

	// 1. Logout sending refresh token
	outResp, err := env.PostJSON("/api/v1/auth/logout", map[string]string{"token": adminRefresh}, nil)
	if err != nil || outResp.StatusCode != http.StatusOK {
		t.Fatalf("logout failed: %v", err)
	}

	// 2. Attempt refresh
	refResp, err := env.PostJSON("/api/v1/auth/token/refresh", dto.RefreshTokenRequest{
		RefreshToken: adminRefresh,
	}, nil)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	if refResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized after logout, got %d", refResp.StatusCode)
	}
}
