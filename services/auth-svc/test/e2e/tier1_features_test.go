package e2e

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"golang.org/x/crypto/bcrypt"
)

// Tier 1: Feature Coverage (>=5 test cases per feature across 10 features = 50 test cases)

// ---------------------------------------------------------------------------
// 1. Feature: Login (/api/v1/auth/login)
// ---------------------------------------------------------------------------
func TestTier1_Login(t *testing.T) {
	env := NewTestEnv(t)

	// Seed an admin for legacy login
	adminEmail := "login-admin@zentrix.app"
	adminPass := "LoginPass123!"
	h, _ := bcrypt.GenerateFromPassword([]byte(adminPass), bcrypt.DefaultCost)
	adminID := uuid.New()
	env.Store.Admins[adminID] = &entity.Admin{
		ID:           adminID,
		Email:        adminEmail,
		PasswordHash: string(h),
		Role:         "OPERATOR",
		Status:       entity.AdminStatusActive,
	}

	// Seed a regular user (should NOT be able to log in with password)
	userEmail := "login-user@example.com"
	env.Store.Users[201] = &entity.User{
		ID:     201,
		Email:  userEmail,
		Name:   "Trader One",
		Status: entity.UserStatusActive,
	}

	// Case 1.1: Happy Path - Valid Admin credentials
	t.Run("1.1_ValidAdminCredentials_Success", func(t *testing.T) {
		body := dto.LoginRequest{Email: adminEmail, Password: adminPass}
		resp, err := env.PostJSON("/api/v1/auth/login", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
		var result response.ResponseModel
		if err := env.DecodeResponse(resp, &result); err != nil {
			t.Fatalf("failed to decode response: %v", err)
		}
		dataMap, ok := result.Data.(map[string]any)
		if !ok || dataMap["access_token"] == "" || dataMap["refresh_token"] == "" {
			t.Fatalf("expected access_token and refresh_token, got: %v", result.Data)
		}
	})

	// Case 1.2: Case-Insensitive Email normalization
	t.Run("1.2_CaseInsensitiveEmail_Success", func(t *testing.T) {
		body := dto.LoginRequest{Email: "LOGIN-ADMIN@ZENTRIX.APP", Password: adminPass}
		resp, err := env.PostJSON("/api/v1/auth/login", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
	})

	// Case 1.3: User password bypass rejection (Users must authenticate via SSO)
	t.Run("1.3_UserPasswordBypass_Rejected", func(t *testing.T) {
		body := dto.LoginRequest{Email: userEmail, Password: "AnyPassword123!"}
		resp, err := env.PostJSON("/api/v1/auth/login", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d", resp.StatusCode)
		}
		var result response.ResponseModel
		_ = env.DecodeResponse(resp, &result)
		if !strings.Contains(result.Message, "SSO") {
			t.Fatalf("expected error message mentioning SSO, got %q", result.Message)
		}
	})

	// Case 1.4: Non-existent email
	t.Run("1.4_NonExistentEmail_Unauthorized", func(t *testing.T) {
		body := dto.LoginRequest{Email: "unknown-account@domain.com", Password: "SomePassword123!"}
		resp, err := env.PostJSON("/api/v1/auth/login", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized, got %d", resp.StatusCode)
		}
	})

	// Case 1.5: Wrong password for admin
	t.Run("1.5_WrongPassword_Unauthorized", func(t *testing.T) {
		body := dto.LoginRequest{Email: adminEmail, Password: "IncorrectPassword!"}
		resp, err := env.PostJSON("/api/v1/auth/login", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized, got %d", resp.StatusCode)
		}
	})
}

// ---------------------------------------------------------------------------
// 2. Feature: AdminLogin (/api/v1/auth/admin/login)
// ---------------------------------------------------------------------------
func TestTier1_AdminLogin(t *testing.T) {
	env := NewTestEnv(t)

	// Seed active admin
	activeAdminEmail := "active-admin@zentrix.app"
	adminPass := "AdminSecurePass123!"
	h, _ := bcrypt.GenerateFromPassword([]byte(adminPass), bcrypt.DefaultCost)
	adminID := uuid.New()
	env.Store.Admins[adminID] = &entity.Admin{
		ID:           adminID,
		Email:        activeAdminEmail,
		PasswordHash: string(h),
		Role:         "OPERATOR",
		Status:       entity.AdminStatusActive,
	}

	// Seed super-admin
	superEmail := "super-admin@zentrix.app"
	superID := uuid.New()
	env.Store.Admins[superID] = &entity.Admin{
		ID:           superID,
		Email:        superEmail,
		PasswordHash: string(h),
		Role:         "SUPER_ADMIN",
		Status:       entity.AdminStatusActive,
	}

	// Seed locked admin
	lockedAdminEmail := "locked-admin@zentrix.app"
	lockedID := uuid.New()
	env.Store.Admins[lockedID] = &entity.Admin{
		ID:           lockedID,
		Email:        lockedAdminEmail,
		PasswordHash: string(h),
		Role:         "OPERATOR",
		Status:       "LOCKED",
	}

	// Case 2.1: Active operator login success
	t.Run("2.1_ActiveOperator_Success", func(t *testing.T) {
		body := dto.AdminLoginRequest{Email: activeAdminEmail, Password: adminPass}
		resp, err := env.PostJSON("/api/v1/auth/admin/login", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
		var result response.ResponseModel
		_ = env.DecodeResponse(resp, &result)
		dataMap := result.Data.(map[string]any)
		if dataMap["role"] != "OPERATOR" || dataMap["access_token"] == "" {
			t.Fatalf("unexpected admin response: %v", dataMap)
		}
	})

	// Case 2.2: Active super-admin login success
	t.Run("2.2_SuperAdmin_Success", func(t *testing.T) {
		body := dto.AdminLoginRequest{Email: superEmail, Password: adminPass}
		resp, err := env.PostJSON("/api/v1/auth/admin/login", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
		var result response.ResponseModel
		_ = env.DecodeResponse(resp, &result)
		dataMap := result.Data.(map[string]any)
		if dataMap["role"] != "SUPER_ADMIN" {
			t.Fatalf("expected SUPER_ADMIN, got: %v", dataMap["role"])
		}
	})

	// Case 2.3: Locked admin account rejection (403 Forbidden)
	t.Run("2.3_LockedAccount_Forbidden", func(t *testing.T) {
		body := dto.AdminLoginRequest{Email: lockedAdminEmail, Password: adminPass}
		resp, err := env.PostJSON("/api/v1/auth/admin/login", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden, got %d", resp.StatusCode)
		}
	})

	// Case 2.4: Wrong password rejection
	t.Run("2.4_WrongPassword_Unauthorized", func(t *testing.T) {
		body := dto.AdminLoginRequest{Email: activeAdminEmail, Password: "BadPassword123!"}
		resp, err := env.PostJSON("/api/v1/auth/admin/login", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized, got %d", resp.StatusCode)
		}
	})

	// Case 2.5: Non-existent admin rejection
	t.Run("2.5_NonExistentAdmin_Unauthorized", func(t *testing.T) {
		body := dto.AdminLoginRequest{Email: "missing-admin@zentrix.app", Password: adminPass}
		resp, err := env.PostJSON("/api/v1/auth/admin/login", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized, got %d", resp.StatusCode)
		}
	})
}

// ---------------------------------------------------------------------------
// 3. Feature: SSOAuthorize (/api/v1/auth/sso/authorize)
// ---------------------------------------------------------------------------
func TestTier1_SSOAuthorize(t *testing.T) {
	env := NewTestEnv(t)

	// Case 3.1: Valid tenant & allowed redirect_uri
	t.Run("3.1_ValidTenantAndRedirect_Success", func(t *testing.T) {
		body := dto.SSOAuthorizeRequest{
			TenantCode:  "exness",
			RedirectURI: "https://portal.zentrix.app/callback",
		}
		resp, err := env.PostJSON("/api/v1/auth/sso/authorize", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
		var result response.ResponseModel
		_ = env.DecodeResponse(resp, &result)
		dataMap := result.Data.(map[string]any)
		authURL, ok := dataMap["authorization_url"].(string)
		ticket, ok2 := dataMap["login_ticket"].(string)
		if !ok || authURL == "" || !ok2 || ticket == "" {
			t.Fatalf("expected authorization_url and login_ticket, got: %v", dataMap)
		}
	})

	// Case 3.2: PKCE code challenge & state present in authorization_url
	t.Run("3.2_PKCEParametersPresent_Success", func(t *testing.T) {
		body := dto.SSOAuthorizeRequest{
			TenantCode:  "xm",
			RedirectURI: "https://portal.zentrix.app/callback",
		}
		resp, err := env.PostJSON("/api/v1/auth/sso/authorize", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
		var result response.ResponseModel
		_ = env.DecodeResponse(resp, &result)
		dataMap := result.Data.(map[string]any)
		authURL := dataMap["authorization_url"].(string)
		if !strings.Contains(authURL, "code_challenge=") || !strings.Contains(authURL, "code_challenge_method=S256") {
			t.Fatalf("authorization_url missing PKCE params: %s", authURL)
		}
	})

	// Case 3.3: Unknown tenant code rejection
	t.Run("3.3_UnknownTenant_NotFoundOrBadRequest", func(t *testing.T) {
		body := dto.SSOAuthorizeRequest{
			TenantCode:  "nonexistent-tenant",
			RedirectURI: "https://portal.zentrix.app/callback",
		}
		resp, err := env.PostJSON("/api/v1/auth/sso/authorize", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected error status (400/401/404), got %d", resp.StatusCode)
		}
	})

	// Case 3.4: Unregistered redirect URI rejection (400 Bad Request)
	t.Run("3.4_UnregisteredRedirectURI_BadRequest", func(t *testing.T) {
		body := dto.SSOAuthorizeRequest{
			TenantCode:  "exness",
			RedirectURI: "https://attacker.com/steal-code",
		}
		resp, err := env.PostJSON("/api/v1/auth/sso/authorize", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request for unapproved redirect, got %d", resp.StatusCode)
		}
	})

	// Case 3.5: Inactive tenant rejection
	t.Run("3.5_InactiveTenant_Rejected", func(t *testing.T) {
		inactiveTenantID := uuid.New()
		env.Store.Tenants[inactiveTenantID] = &entity.Tenant{
			ID:        inactiveTenantID,
			Code:      "inactive-broker",
			Name:      "Suspended Broker",
			Status:    "SUSPENDED",
			SsoIssuer: env.BrokerIdP.Issuer,
		}
		body := dto.SSOAuthorizeRequest{
			TenantCode:  "inactive-broker",
			RedirectURI: "https://portal.zentrix.app/callback",
		}
		resp, err := env.PostJSON("/api/v1/auth/sso/authorize", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode == http.StatusOK {
			t.Fatalf("expected error for inactive tenant, got 200 OK")
		}
	})
}

// ---------------------------------------------------------------------------
// 4. Feature: SSOCallback (/api/v1/auth/sso/callback)
// ---------------------------------------------------------------------------
func TestTier1_SSOCallback(t *testing.T) {
	env := NewTestEnv(t)
	redirectURI := "https://portal.zentrix.app/callback"

	// Step A: Authorize first to obtain a genuine login ticket & state
	authResp, err := env.PostJSON("/api/v1/auth/sso/authorize", dto.SSOAuthorizeRequest{
		TenantCode:  "exness",
		RedirectURI: redirectURI,
	}, nil)
	if err != nil || authResp.StatusCode != http.StatusOK {
		t.Fatalf("failed to authorize: %v", err)
	}
	var authResult response.ResponseModel
	_ = env.DecodeResponse(authResp, &authResult)
	authData := authResult.Data.(map[string]any)
	loginTicket := authData["login_ticket"].(string)
	authURL := authData["authorization_url"].(string)

	parsedURL, _ := url.Parse(authURL)
	state := parsedURL.Query().Get("state")
	codeChallenge := parsedURL.Query().Get("code_challenge")

	// Case 4.1: First-time SSO login provisions User & TenantUser (F2)
	t.Run("4.1_FirstTimeSSOLogin_ProvisionsF2User", func(t *testing.T) {
		// Mock IdP issues code for a new broker client
		code := "valid-code-first-time"
		env.BrokerIdP.mu.Lock()
		env.BrokerIdP.AuthCodes[code] = &mockAuthCode{
			ClientID:    env.BrokerIdP.ClientID,
			RedirectURI: redirectURI,
			Challenge:   codeChallenge,
			Nonce:       "nonce-123",
			Sub:         "exness-trader-9001",
			Email:       "trader-9001@example.com",
			Name:        "New Trader",
			Verified:    true,
			Expires:     time.Now().Add(5 * time.Minute),
		}
		env.BrokerIdP.mu.Unlock()

		callbackReq := dto.SSOLoginRequest{
			TenantCode:  "exness",
			Code:        code,
			State:       state,
			LoginTicket: loginTicket,
		}

		resp, err := env.PostJSON("/api/v1/auth/sso/callback", callbackReq, nil)
		if err != nil {
			t.Fatalf("callback failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
		var result response.ResponseModel
		_ = env.DecodeResponse(resp, &result)
		dataMap := result.Data.(map[string]any)
		if dataMap["access_token"] == "" || dataMap["refresh_token"] == "" {
			t.Fatalf("expected tokens in response: %v", dataMap)
		}
		if dataMap["email"] != "trader-9001@example.com" {
			t.Fatalf("expected email trader-9001@example.com, got %v", dataMap["email"])
		}
	})

	// Case 4.2: Returning user login retrieves existing user
	t.Run("4.2_ReturningUserLogin_Success", func(t *testing.T) {
		// Re-authorize to get fresh ticket
		freshAuthResp, _ := env.PostJSON("/api/v1/auth/sso/authorize", dto.SSOAuthorizeRequest{
			TenantCode:  "exness",
			RedirectURI: redirectURI,
		}, nil)
		var freshAuthRes response.ResponseModel
		_ = env.DecodeResponse(freshAuthResp, &freshAuthRes)
		freshData := freshAuthRes.Data.(map[string]any)
		freshTicket := freshData["login_ticket"].(string)
		freshURL, _ := url.Parse(freshData["authorization_url"].(string))
		freshState := freshURL.Query().Get("state")
		freshChallenge := freshURL.Query().Get("code_challenge")

		code := "valid-code-returning"
		env.BrokerIdP.mu.Lock()
		env.BrokerIdP.AuthCodes[code] = &mockAuthCode{
			ClientID:    env.BrokerIdP.ClientID,
			RedirectURI: redirectURI,
			Challenge:   freshChallenge,
			Nonce:       "nonce-456",
			Sub:         "exness-trader-9001", // same external UUID
			Email:       "trader-9001@example.com",
			Name:        "New Trader",
			Verified:    true,
			Expires:     time.Now().Add(5 * time.Minute),
		}
		env.BrokerIdP.mu.Unlock()

		resp, err := env.PostJSON("/api/v1/auth/sso/callback", dto.SSOLoginRequest{
			TenantCode:  "exness",
			Code:        code,
			State:       freshState,
			LoginTicket: freshTicket,
		}, nil)
		if err != nil {
			t.Fatalf("callback failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
	})

	// Case 4.3: State mismatch rejection (401 Unauthorized)
	t.Run("4.3_StateMismatch_Unauthorized", func(t *testing.T) {
		resp, err := env.PostJSON("/api/v1/auth/sso/callback", dto.SSOLoginRequest{
			TenantCode:  "exness",
			Code:        "any-code",
			State:       "tampered-state-xyz",
			LoginTicket: loginTicket,
		}, nil)
		if err != nil {
			t.Fatalf("callback failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized for state mismatch, got %d", resp.StatusCode)
		}
	})

	// Case 4.4: Invalid or forged login ticket rejection (401 Unauthorized)
	t.Run("4.4_ForgedTicket_Unauthorized", func(t *testing.T) {
		resp, err := env.PostJSON("/api/v1/auth/sso/callback", dto.SSOLoginRequest{
			TenantCode:  "exness",
			Code:        "any-code",
			State:       state,
			LoginTicket: "forged-invalid-ticket-payload",
		}, nil)
		if err != nil {
			t.Fatalf("callback failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized for forged ticket, got %d", resp.StatusCode)
		}
	})

	// Case 4.5: Unverified email linking rejection (403 Forbidden)
	t.Run("4.5_UnverifiedEmailCrossLink_Forbidden", func(t *testing.T) {
		// Existing verified user
		existingEmail := "verified-trader@domain.com"
		env.Store.Users[501] = &entity.User{
			ID:            501,
			Email:         existingEmail,
			EmailVerified: true,
			Status:        entity.UserStatusActive,
		}

		freshAuthResp, _ := env.PostJSON("/api/v1/auth/sso/authorize", dto.SSOAuthorizeRequest{
			TenantCode:  "xm",
			RedirectURI: redirectURI,
		}, nil)
		var freshAuthRes response.ResponseModel
		_ = env.DecodeResponse(freshAuthResp, &freshAuthRes)
		freshData := freshAuthRes.Data.(map[string]any)
		freshTicket := freshData["login_ticket"].(string)
		freshURL, _ := url.Parse(freshData["authorization_url"].(string))

		code := "code-unverified-email"
		env.BrokerIdP.mu.Lock()
		env.BrokerIdP.AuthCodes[code] = &mockAuthCode{
			ClientID:    env.BrokerIdP.ClientID,
			RedirectURI: redirectURI,
			Challenge:   freshURL.Query().Get("code_challenge"),
			Nonce:       "nonce-unv",
			Sub:         "xm-unverified-sub",
			Email:       existingEmail,
			Name:        "Impostor",
			Verified:    false, // Broker did NOT verify email!
			Expires:     time.Now().Add(5 * time.Minute),
		}
		env.BrokerIdP.mu.Unlock()

		resp, err := env.PostJSON("/api/v1/auth/sso/callback", dto.SSOLoginRequest{
			TenantCode:  "xm",
			Code:        code,
			State:       freshURL.Query().Get("state"),
			LoginTicket: freshTicket,
		}, nil)
		if err != nil {
			t.Fatalf("callback failed: %v", err)
		}
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for unverified email claiming existing account, got %d", resp.StatusCode)
		}
	})
}

// ---------------------------------------------------------------------------
// 5. Feature: RefreshToken (/api/v1/auth/token/refresh)
// ---------------------------------------------------------------------------
func TestTier1_RefreshToken(t *testing.T) {
	env := NewTestEnv(t)

	// Seed user & membership
	tenantID := uuid.MustParse("00000000-0000-0000-0000-00000000e001")
	userID := uint64(301)
	memID := uuid.New()
	env.Store.Users[userID] = &entity.User{
		ID:     userID,
		Email:  "refresh-trader@domain.com",
		Status: entity.UserStatusActive,
	}
	env.Store.TenantUsers[memID] = &entity.TenantUser{
		ID:       memID,
		TenantID: tenantID,
		UserID:   userID,
		Role:     entity.RoleF1,
		Status:   entity.TenantUserStatusActive,
	}

	userRefresh, _ := env.JWTKeys.Signer.GenerateRefreshToken(security.UserTokenClaims{
		UserID:       uint(userID),
		TenantID:     tenantID,
		TenantUserID: memID,
		Role:         entity.RoleF1,
	})

	// Seed admin
	adminID := uuid.MustParse("00000000-0000-0000-0000-00000000a001")
	adminRefresh, _ := env.JWTKeys.Signer.GenerateAdminRefreshToken(adminID.String(), "OPERATOR")

	// Case 5.1: User refresh token rotation success
	t.Run("5.1_UserRefreshToken_Success", func(t *testing.T) {
		body := dto.RefreshTokenRequest{RefreshToken: userRefresh}
		resp, err := env.PostJSON("/api/v1/auth/token/refresh", body, nil)
		if err != nil {
			t.Fatalf("refresh failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
		var result response.ResponseModel
		_ = env.DecodeResponse(resp, &result)
		dataMap := result.Data.(map[string]any)
		if dataMap["access_token"] == "" || dataMap["refresh_token"] == "" {
			t.Fatalf("expected token pair: %v", dataMap)
		}
	})

	// Case 5.2: Admin refresh token rotation success
	t.Run("5.2_AdminRefreshToken_Success", func(t *testing.T) {
		body := dto.RefreshTokenRequest{RefreshToken: adminRefresh}
		resp, err := env.PostJSON("/api/v1/auth/token/refresh", body, nil)
		if err != nil {
			t.Fatalf("refresh failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
		var result response.ResponseModel
		_ = env.DecodeResponse(resp, &result)
		dataMap := result.Data.(map[string]any)
		if dataMap["access_token"] == "" || dataMap["refresh_token"] == "" {
			t.Fatalf("expected token pair: %v", dataMap)
		}
	})

	// Case 5.3: Access token presented to refresh endpoint rejected (401 Unauthorized)
	t.Run("5.3_AccessTokenPresentedAsRefresh_Unauthorized", func(t *testing.T) {
		userAccess, _ := env.JWTKeys.Signer.GenerateAccessToken(security.UserTokenClaims{
			UserID:       uint(userID),
			TenantID:     tenantID,
			TenantUserID: memID,
			Role:         entity.RoleF1,
		})
		body := dto.RefreshTokenRequest{RefreshToken: userAccess}
		resp, err := env.PostJSON("/api/v1/auth/token/refresh", body, nil)
		if err != nil {
			t.Fatalf("refresh failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized when access token is sent to refresh, got %d", resp.StatusCode)
		}
	})

	// Case 5.4: Refresh token for locked user rejected (403 Forbidden)
	t.Run("5.4_LockedUserRefresh_Forbidden", func(t *testing.T) {
		env.Store.Users[userID].Status = "LOCKED"
		body := dto.RefreshTokenRequest{RefreshToken: userRefresh}
		resp, err := env.PostJSON("/api/v1/auth/token/refresh", body, nil)
		if err != nil {
			t.Fatalf("refresh failed: %v", err)
		}
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for locked user refresh, got %d", resp.StatusCode)
		}
		env.Store.Users[userID].Status = entity.UserStatusActive // restore
	})

	// Case 5.5: Suspended tenant membership rejection (403 Forbidden)
	t.Run("5.5_SuspendedMembershipRefresh_Forbidden", func(t *testing.T) {
		env.Store.TenantUsers[memID].Status = "SUSPENDED"
		body := dto.RefreshTokenRequest{RefreshToken: userRefresh}
		resp, err := env.PostJSON("/api/v1/auth/token/refresh", body, nil)
		if err != nil {
			t.Fatalf("refresh failed: %v", err)
		}
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for suspended membership, got %d", resp.StatusCode)
		}
		env.Store.TenantUsers[memID].Status = entity.TenantUserStatusActive // restore
	})
}

// ---------------------------------------------------------------------------
// 6. Feature: Logout (/api/v1/auth/logout)
// ---------------------------------------------------------------------------
func TestTier1_Logout(t *testing.T) {
	env := NewTestEnv(t)

	userToken := env.JWTKeys.UserToken(t)

	// Case 6.1: Valid user token in body logout success
	t.Run("6.1_UserTokenInBody_Success", func(t *testing.T) {
		body := map[string]string{"token": userToken}
		resp, err := env.PostJSON("/api/v1/auth/logout", body, nil)
		if err != nil {
			t.Fatalf("logout failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
	})

	// Case 6.2: Valid admin token in Authorization header logout success
	t.Run("6.2_AdminTokenInHeader_Success", func(t *testing.T) {
		adminToken := env.JWTKeys.AdminToken(t)
		headers := map[string]string{"Authorization": "Bearer " + adminToken}
		resp, err := env.PostJSON("/api/v1/auth/logout", map[string]any{}, headers)
		if err != nil {
			t.Fatalf("logout failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
	})

	// Case 6.3: Idempotent logout (repeated logout returns 200 OK)
	t.Run("6.3_IdempotentLogout_Success", func(t *testing.T) {
		body := map[string]string{"token": userToken}
		resp, err := env.PostJSON("/api/v1/auth/logout", body, nil)
		if err != nil {
			t.Fatalf("logout failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK on repeated logout, got %d", resp.StatusCode)
		}
	})

	// Case 6.4: Empty payload logout
	t.Run("6.4_EmptyPayload_Success", func(t *testing.T) {
		resp, err := env.PostJSON("/api/v1/auth/logout", map[string]any{}, nil)
		if err != nil {
			t.Fatalf("logout failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
	})

	// Case 6.5: Verify response payload structure
	t.Run("6.5_ResponsePayloadStructure_Success", func(t *testing.T) {
		resp, err := env.PostJSON("/api/v1/auth/logout", map[string]string{"token": "tok-123"}, nil)
		if err != nil {
			t.Fatalf("logout failed: %v", err)
		}
		var result response.ResponseModel
		_ = env.DecodeResponse(resp, &result)
		if result.StatusCode != http.StatusOK || !strings.Contains(result.Message, "logged out") {
			t.Fatalf("unexpected logout response model: %v", result)
		}
	})
}

// ---------------------------------------------------------------------------
// 7. Feature: RevokeToken (/api/v1/auth/token/revoke)
// ---------------------------------------------------------------------------
func TestTier1_RevokeToken(t *testing.T) {
	env := NewTestEnv(t)

	// Case 7.1: Revoke access token hint
	t.Run("7.1_RevokeAccessTokenHint_Success", func(t *testing.T) {
		token := "access-token-to-revoke"
		body := map[string]string{"token": token, "token_type_hint": "access_token"}
		resp, err := env.PostJSON("/api/v1/auth/token/revoke", body, nil)
		if err != nil {
			t.Fatalf("revoke failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
		if !env.Store.RevokedTokens[token] {
			t.Fatalf("token was not marked revoked in store")
		}
	})

	// Case 7.2: Revoke refresh token hint
	t.Run("7.2_RevokeRefreshTokenHint_Success", func(t *testing.T) {
		token := "refresh-token-to-revoke"
		body := map[string]string{"token": token, "token_type_hint": "refresh_token"}
		resp, err := env.PostJSON("/api/v1/auth/token/revoke", body, nil)
		if err != nil {
			t.Fatalf("revoke failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
	})

	// Case 7.3: Revoke without hint
	t.Run("7.3_RevokeWithoutHint_Success", func(t *testing.T) {
		token := "token-without-hint"
		body := map[string]string{"token": token}
		resp, err := env.PostJSON("/api/v1/auth/token/revoke", body, nil)
		if err != nil {
			t.Fatalf("revoke failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
	})

	// Case 7.4: Empty token field rejection (400 Bad Request)
	t.Run("7.4_EmptyToken_BadRequest", func(t *testing.T) {
		body := map[string]string{"token": ""}
		resp, err := env.PostJSON("/api/v1/auth/token/revoke", body, nil)
		if err != nil {
			t.Fatalf("revoke failed: %v", err)
		}
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request for empty token revocation, got %d", resp.StatusCode)
		}
	})

	// Case 7.5: Idempotent revocation of already revoked token
	t.Run("7.5_IdempotentRevocation_Success", func(t *testing.T) {
		token := "idempotent-token"
		body := map[string]string{"token": token}
		_, _ = env.PostJSON("/api/v1/auth/token/revoke", body, nil)
		resp, err := env.PostJSON("/api/v1/auth/token/revoke", body, nil)
		if err != nil {
			t.Fatalf("revoke failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK on repeated revocation, got %d", resp.StatusCode)
		}
	})
}

// ---------------------------------------------------------------------------
// 8. Feature: Me (/api/v1/auth/me)
// ---------------------------------------------------------------------------
func TestTier1_Me(t *testing.T) {
	env := NewTestEnv(t)

	// Seed user
	userID := uint64(401)
	env.Store.Users[userID] = &entity.User{
		ID:            userID,
		Email:         "me-user@example.com",
		Name:          "Profile Trader",
		EmailVerified: true,
		Status:        entity.UserStatusActive,
	}

	token, _ := env.JWTKeys.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID:       uint(userID),
		TenantID:     uuid.New(),
		TenantUserID: uuid.New(),
		Role:         "F1",
	})

	// Case 8.1: Valid user token retrieves profile
	t.Run("8.1_ValidToken_ProfileRetrieved", func(t *testing.T) {
		headers := map[string]string{"Authorization": "Bearer " + token}
		resp, err := env.Get("/api/v1/auth/me", headers)
		if err != nil {
			t.Fatalf("get profile failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
		var result response.ResponseModel
		_ = env.DecodeResponse(resp, &result)
		dataMap := result.Data.(map[string]any)
		if dataMap["email"] != "me-user@example.com" || dataMap["name"] != "Profile Trader" {
			t.Fatalf("unexpected profile data: %v", dataMap)
		}
	})

	// Case 8.2: Verified email flag true in profile
	t.Run("8.2_VerifiedEmailFlag_True", func(t *testing.T) {
		headers := map[string]string{"Authorization": "Bearer " + token}
		resp, _ := env.Get("/api/v1/auth/me", headers)
		var result response.ResponseModel
		_ = env.DecodeResponse(resp, &result)
		dataMap := result.Data.(map[string]any)
		if dataMap["email_verified"] != true {
			t.Fatalf("expected email_verified true, got %v", dataMap["email_verified"])
		}
	})

	// Case 8.3: Missing Authorization header rejection (401 Unauthorized)
	t.Run("8.3_MissingAuthHeader_Unauthorized", func(t *testing.T) {
		resp, err := env.Get("/api/v1/auth/me", nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized when missing Authorization header, got %d", resp.StatusCode)
		}
	})

	// Case 8.4: Invalid / corrupted Bearer token rejection
	t.Run("8.4_CorruptedToken_Unauthorized", func(t *testing.T) {
		headers := map[string]string{"Authorization": "Bearer corrupted.token.string"}
		resp, err := env.Get("/api/v1/auth/me", headers)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized for corrupted token, got %d", resp.StatusCode)
		}
	})

	// Case 8.5: User not found in store rejection
	t.Run("8.5_UserNotFoundInStore_Unauthorized", func(t *testing.T) {
		ghostToken, _ := env.JWTKeys.Signer.GenerateAccessToken(security.UserTokenClaims{
			UserID:       99999, // non-existent
			TenantID:     uuid.New(),
			TenantUserID: uuid.New(),
			Role:         "F2",
		})
		headers := map[string]string{"Authorization": "Bearer " + ghostToken}
		resp, err := env.Get("/api/v1/auth/me", headers)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized for non-existent user, got %d", resp.StatusCode)
		}
	})
}

// ---------------------------------------------------------------------------
// 9. Feature: JWKS (/.well-known/jwks.json)
// ---------------------------------------------------------------------------
func TestTier1_JWKS(t *testing.T) {
	env := NewTestEnv(t)

	// Case 9.1: Status 200 OK
	t.Run("9.1_Status200_Success", func(t *testing.T) {
		resp, err := env.Get("/.well-known/jwks.json", nil)
		if err != nil {
			t.Fatalf("jwks failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
	})

	// Case 9.2: Keys array present
	t.Run("9.2_KeysArrayPresent_Success", func(t *testing.T) {
		resp, _ := env.Get("/.well-known/jwks.json", nil)
		var body map[string]any
		_ = env.DecodeResponse(resp, &body)
		keys, ok := body["keys"].([]any)
		if !ok || len(keys) == 0 {
			t.Fatalf("expected non-empty keys array, got: %v", body)
		}
	})

	// Case 9.3: Key type is RSA and use is sig
	t.Run("9.3_KeyTypeRSAAndSig_Success", func(t *testing.T) {
		resp, _ := env.Get("/.well-known/jwks.json", nil)
		var body struct {
			Keys []map[string]string `json:"keys"`
		}
		_ = env.DecodeResponse(resp, &body)
		k := body.Keys[0]
		if k["kty"] != "RSA" || k["use"] != "sig" {
			t.Fatalf("expected kty: RSA, use: sig; got: %v", k)
		}
	})

	// Case 9.4: Alg is RS256 and KID matches issuer
	t.Run("9.4_AlgRS256AndKID_Success", func(t *testing.T) {
		resp, _ := env.Get("/.well-known/jwks.json", nil)
		var body struct {
			Keys []map[string]string `json:"keys"`
		}
		_ = env.DecodeResponse(resp, &body)
		k := body.Keys[0]
		if k["alg"] != "RS256" || k["kid"] != jwttest.KeyID {
			t.Fatalf("expected alg: RS256, kid: %s; got: %v", jwttest.KeyID, k)
		}
	})

	// Case 9.5: Modulus (n) and Exponent (e) present
	t.Run("9.5_ModulusAndExponent_Success", func(t *testing.T) {
		resp, _ := env.Get("/.well-known/jwks.json", nil)
		var body struct {
			Keys []map[string]string `json:"keys"`
		}
		_ = env.DecodeResponse(resp, &body)
		k := body.Keys[0]
		if k["n"] == "" || k["e"] == "" {
			t.Fatalf("expected non-empty n and e in JWK: %v", k)
		}
	})
}

// ---------------------------------------------------------------------------
// 10. Feature: OpenIDConfiguration (/.well-known/openid-configuration)
// ---------------------------------------------------------------------------
func TestTier1_OpenIDConfiguration(t *testing.T) {
	env := NewTestEnv(t)

	// Case 10.1: Status 200 OK
	t.Run("10.1_Status200_Success", func(t *testing.T) {
		resp, err := env.Get("/.well-known/openid-configuration", nil)
		if err != nil {
			t.Fatalf("openid-configuration failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
	})

	// Case 10.2: Issuer present
	t.Run("10.2_IssuerPresent_Success", func(t *testing.T) {
		resp, _ := env.Get("/.well-known/openid-configuration", nil)
		var body map[string]any
		_ = env.DecodeResponse(resp, &body)
		if body["issuer"] == "" {
			t.Fatalf("expected issuer, got empty")
		}
	})

	// Case 10.3: Authorization & Token endpoints present
	t.Run("10.3_EndpointsPresent_Success", func(t *testing.T) {
		resp, _ := env.Get("/.well-known/openid-configuration", nil)
		var body map[string]any
		_ = env.DecodeResponse(resp, &body)
		if body["authorization_endpoint"] == "" || body["token_endpoint"] == "" {
			t.Fatalf("missing authorization or token endpoint: %v", body)
		}
	})

	// Case 10.4: JWKS URI present
	t.Run("10.4_JwksURIPresent_Success", func(t *testing.T) {
		resp, _ := env.Get("/.well-known/openid-configuration", nil)
		var body map[string]any
		_ = env.DecodeResponse(resp, &body)
		if body["jwks_uri"] == "" {
			t.Fatalf("missing jwks_uri: %v", body)
		}
	})

	// Case 10.5: Response types and signing algorithms supported
	t.Run("10.5_SupportedAlgorithms_Success", func(t *testing.T) {
		resp, _ := env.Get("/.well-known/openid-configuration", nil)
		var body map[string]any
		_ = env.DecodeResponse(resp, &body)
		algs, ok := body["id_token_signing_alg_values_supported"].([]any)
		if !ok || len(algs) == 0 {
			t.Fatalf("missing id_token_signing_alg_values_supported: %v", body)
		}
	})
}
