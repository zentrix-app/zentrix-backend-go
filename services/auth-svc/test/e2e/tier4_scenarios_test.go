package e2e

import (
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"golang.org/x/crypto/bcrypt"
)

// Tier 4: Real-World Application Scenarios

// ---------------------------------------------------------------------------
// Scenario 1: Multi-Tenant Broker User Journey
// ---------------------------------------------------------------------------
func TestTier4_Scenario1_MultiTenantBrokerUserJourney(t *testing.T) {
	env := NewTestEnv(t)
	redirectURI := "https://portal.zentrix.app/callback"

	// 1. Trader starts SSO login for broker "exness"
	authResp, err := env.PostJSON("/api/v1/auth/sso/authorize", dto.SSOAuthorizeRequest{
		TenantCode:  "exness",
		RedirectURI: redirectURI,
	}, nil)
	if err != nil || authResp.StatusCode != http.StatusOK {
		t.Fatalf("step 1 failed: %v", err)
	}
	var authRes response.ResponseModel
	_ = env.DecodeResponse(authResp, &authRes)
	authData := authRes.Data.(map[string]any)
	loginTicket := authData["login_ticket"].(string)
	parsedURL, _ := url.Parse(authData["authorization_url"].(string))
	state := parsedURL.Query().Get("state")
	challenge := parsedURL.Query().Get("code_challenge")

	// 2. Broker IdP completes authentication & redirects with authorization code
	code := "scenario1-trader-auth-code"
	env.BrokerIdP.mu.Lock()
	env.BrokerIdP.AuthCodes[code] = &mockAuthCode{
		ClientID:    env.BrokerIdP.ClientID,
		RedirectURI: redirectURI,
		Challenge:   challenge,
		Nonce:       "scenario1-nonce",
		Sub:         "exness-trader-uuid-101",
		Email:       "trader-vietnam@domain.vn",
		Name:        "Nguyen Van A",
		Verified:    true,
		Expires:     time.Now().Add(5 * time.Minute),
	}
	env.BrokerIdP.mu.Unlock()

	// 3. Frontend exchanges code at /api/v1/auth/sso/callback
	callbackResp, err := env.PostJSON("/api/v1/auth/sso/callback", dto.SSOLoginRequest{
		TenantCode:  "exness",
		Code:        code,
		State:       state,
		LoginTicket: loginTicket,
	}, nil)
	if err != nil || callbackResp.StatusCode != http.StatusOK {
		t.Fatalf("step 3 callback failed: %v, status %d", err, callbackResp.StatusCode)
	}
	var callbackRes response.ResponseModel
	_ = env.DecodeResponse(callbackResp, &callbackRes)
	cbData := callbackRes.Data.(map[string]any)
	accessToken := cbData["access_token"].(string)
	refreshToken := cbData["refresh_token"].(string)

	if accessToken == "" || refreshToken == "" {
		t.Fatalf("expected tokens in callback response: %v", cbData)
	}

	// 4. Authenticated trader fetches own profile
	profileResp, err := env.Get("/api/v1/auth/me", map[string]string{
		"Authorization": "Bearer " + accessToken,
	})
	if err != nil || profileResp.StatusCode != http.StatusOK {
		t.Fatalf("step 4 profile fetch failed: %v, status %d", err, profileResp.StatusCode)
	}
	var profileRes response.ResponseModel
	_ = env.DecodeResponse(profileResp, &profileRes)
	profileData := profileRes.Data.(map[string]any)
	if profileData["email"] != "trader-vietnam@domain.vn" || profileData["name"] != "Nguyen Van A" {
		t.Fatalf("unexpected profile info: %v", profileData)
	}

	// 5. Trader refreshes session token
	refreshResp, err := env.PostJSON("/api/v1/auth/token/refresh", dto.RefreshTokenRequest{
		RefreshToken: refreshToken,
	}, nil)
	if err != nil || refreshResp.StatusCode != http.StatusOK {
		t.Fatalf("step 5 refresh failed: %v, status %d", err, refreshResp.StatusCode)
	}
	var refreshRes response.ResponseModel
	_ = env.DecodeResponse(refreshResp, &refreshRes)
	refData := refreshRes.Data.(map[string]any)
	freshAccess := refData["access_token"].(string)

	// 6. Verify fresh access token accesses profile cleanly
	prof2Resp, err := env.Get("/api/v1/auth/me", map[string]string{
		"Authorization": "Bearer " + freshAccess,
	})
	if err != nil || prof2Resp.StatusCode != http.StatusOK {
		t.Fatalf("step 6 profile check with refreshed token failed: %v", err)
	}

	// 7. Trader attempts unauthorized password login bypass and is firmly rejected
	bypassResp, err := env.PostJSON("/api/v1/auth/login", dto.LoginRequest{
		Email:    "trader-vietnam@domain.vn",
		Password: "ArbitraryPassword123!",
	}, nil)
	if err != nil {
		t.Fatalf("step 7 request failed: %v", err)
	}
	if bypassResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request when user attempts password login bypass, got %d", bypassResp.StatusCode)
	}
}

// ---------------------------------------------------------------------------
// Scenario 2: Operator Admin Workflow & Security Lock
// ---------------------------------------------------------------------------
func TestTier4_Scenario2_OperatorAdminWorkflowAndSecurityLock(t *testing.T) {
	env := NewTestEnv(t)

	// 1. Seed operator
	adminEmail := "sec-ops@zentrix.app"
	adminPass := "ComplexOperatorPass!2026"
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
		TotpCode: "123456",
	}, nil)
	if err != nil || loginResp.StatusCode != http.StatusOK {
		t.Fatalf("step 1 login failed: %v, status %d", err, loginResp.StatusCode)
	}
	var loginRes response.ResponseModel
	_ = env.DecodeResponse(loginResp, &loginRes)
	tokens := loginRes.Data.(map[string]any)
	adminAccess := tokens["access_token"].(string)
	adminRefresh := tokens["refresh_token"].(string)

	// Step 2: System Health and Readiness check
	healthResp, err := env.Get("/health", nil)
	if err != nil || healthResp.StatusCode != http.StatusOK {
		t.Fatalf("step 2 health check failed: %v", err)
	}
	apiHealthResp, err := env.Get("/api/v1/health", nil)
	if err != nil || apiHealthResp.StatusCode != http.StatusOK {
		t.Fatalf("step 2 api health check failed: %v", err)
	}

	// Step 3: Metrics check
	metricsResp, err := env.Get("/metrics", nil)
	if err != nil || metricsResp.StatusCode != http.StatusOK {
		t.Fatalf("step 3 metrics check failed: %v", err)
	}

	// Step 4: Rotate admin session
	rotateResp, err := env.PostJSON("/api/v1/auth/token/refresh", dto.RefreshTokenRequest{
		RefreshToken: adminRefresh,
	}, nil)
	if err != nil || rotateResp.StatusCode != http.StatusOK {
		t.Fatalf("step 4 session rotation failed: %v, status %d", err, rotateResp.StatusCode)
	}
	var rotateRes response.ResponseModel
	_ = env.DecodeResponse(rotateResp, &rotateRes)
	rotatedRefresh := rotateRes.Data.(map[string]any)["refresh_token"].(string)

	// Step 5: Security audit event triggers lock on operator account
	env.Store.mu.Lock()
	env.Store.Admins[adminID].Status = "LOCKED"
	env.Store.mu.Unlock()

	// Step 6: Subsequent refresh attempt is immediately rejected with 403 Forbidden
	lockedRefreshResp, err := env.PostJSON("/api/v1/auth/token/refresh", dto.RefreshTokenRequest{
		RefreshToken: rotatedRefresh,
	}, nil)
	if err != nil {
		t.Fatalf("step 6 request failed: %v", err)
	}
	if lockedRefreshResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for locked operator refresh, got %d", lockedRefreshResp.StatusCode)
	}

	// Step 7: Subsequent admin login is also rejected with 403 Forbidden
	lockedLoginResp, err := env.PostJSON("/api/v1/auth/admin/login", dto.AdminLoginRequest{
		Email:    adminEmail,
		Password: adminPass,
	}, nil)
	if err != nil {
		t.Fatalf("step 7 request failed: %v", err)
	}
	if lockedLoginResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for locked operator login, got %d", lockedLoginResp.StatusCode)
	}
	_ = adminAccess
}

// ---------------------------------------------------------------------------
// Scenario 3: High-Throughput Token Lifecycle & Concurrency
// ---------------------------------------------------------------------------
func TestTier4_Scenario3_HighThroughputTokenLifecycle(t *testing.T) {
	env := NewTestEnv(t)
	redirectURI := "https://portal.zentrix.app/callback"

	const concurrentUsers = 15

	var wg sync.WaitGroup
	errChan := make(chan error, concurrentUsers*3)

	type userSession struct {
		userEmail    string
		accessToken  string
		refreshToken string
	}

	sessions := make([]*userSession, concurrentUsers)

	// Step 1: Concurrent SSO Authorize & Callback for 15 users
	for i := 0; i < concurrentUsers; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()

			userEmail := fmt.Sprintf("burst-user-%d@zentrix.io", idx)
			sub := fmt.Sprintf("burst-sub-%d", idx)

			// Authorize
			authResp, err := env.PostJSON("/api/v1/auth/sso/authorize", dto.SSOAuthorizeRequest{
				TenantCode:  "exness",
				RedirectURI: redirectURI,
			}, nil)
			if err != nil || authResp.StatusCode != http.StatusOK {
				errChan <- fmt.Errorf("user %d auth failed: %v", idx, err)
				return
			}
			var authRes response.ResponseModel
			_ = env.DecodeResponse(authResp, &authRes)
			authData := authRes.Data.(map[string]any)
			ticket := authData["login_ticket"].(string)
			pURL, _ := url.Parse(authData["authorization_url"].(string))
			state := pURL.Query().Get("state")
			challenge := pURL.Query().Get("code_challenge")

			// Register broker code
			code := fmt.Sprintf("burst-code-%d", idx)
			env.BrokerIdP.mu.Lock()
			env.BrokerIdP.AuthCodes[code] = &mockAuthCode{
				ClientID:    env.BrokerIdP.ClientID,
				RedirectURI: redirectURI,
				Challenge:   challenge,
				Nonce:       fmt.Sprintf("burst-nonce-%d", idx),
				Sub:         sub,
				Email:       userEmail,
				Name:        fmt.Sprintf("Burst Trader %d", idx),
				Verified:    true,
				Expires:     time.Now().Add(5 * time.Minute),
			}
			env.BrokerIdP.mu.Unlock()

			// Callback
			cbResp, err := env.PostJSON("/api/v1/auth/sso/callback", dto.SSOLoginRequest{
				TenantCode:  "exness",
				Code:        code,
				State:       state,
				LoginTicket: ticket,
			}, nil)
			if err != nil || cbResp.StatusCode != http.StatusOK {
				errChan <- fmt.Errorf("user %d callback failed: %v", idx, err)
				return
			}
			var cbRes response.ResponseModel
			_ = env.DecodeResponse(cbResp, &cbRes)
			cbData := cbRes.Data.(map[string]any)

			sessions[idx] = &userSession{
				userEmail:    userEmail,
				accessToken:  cbData["access_token"].(string),
				refreshToken: cbData["refresh_token"].(string),
			}
		}()
	}
	wg.Wait()

	// Check errors from Step 1
	select {
	case err := <-errChan:
		t.Fatalf("concurrent login failed: %v", err)
	default:
	}

	// Step 2: Concurrent Profile Fetching for all sessions
	for i := 0; i < concurrentUsers; i++ {
		sess := sessions[i]
		if sess == nil {
			t.Fatalf("session %d is nil", i)
		}
		wg.Add(1)
		go func(s *userSession) {
			defer wg.Done()
			r, err := env.Get("/api/v1/auth/me", map[string]string{
				"Authorization": "Bearer " + s.accessToken,
			})
			if err != nil || r.StatusCode != http.StatusOK {
				errChan <- fmt.Errorf("concurrent profile failed for %s: %v", s.userEmail, err)
				return
			}
		}(sess)
	}
	wg.Wait()

	select {
	case err := <-errChan:
		t.Fatalf("concurrent profile fetch failed: %v", err)
	default:
	}

	// Step 3: Concurrent Token Refresh Bursts
	for i := 0; i < concurrentUsers; i++ {
		sess := sessions[i]
		wg.Add(1)
		go func(s *userSession) {
			defer wg.Done()
			r, err := env.PostJSON("/api/v1/auth/token/refresh", dto.RefreshTokenRequest{
				RefreshToken: s.refreshToken,
			}, nil)
			if err != nil || r.StatusCode != http.StatusOK {
				errChan <- fmt.Errorf("concurrent refresh failed for %s: %v", s.userEmail, err)
				return
			}
		}(sess)
	}
	wg.Wait()

	close(errChan)
	for err := range errChan {
		t.Fatalf("burst token test error: %v", err)
	}
}
