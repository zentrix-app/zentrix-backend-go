package http_test

import (
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
)

// =========================================================================
// SECTION 1: IDOR DEFENSE SUITE (Cross-Tenant, Same-Tenant, Owner, Admin)
// =========================================================================

func TestAdversarial_IDOR_CrossTenant_And_SameTenant_Isolation(t *testing.T) {
	s := setupRoutesTestSuite(t)
	ctx := t.Context()

	// Setup Tenant Alpha and Tenant Beta
	tenantAlpha := uuid.New()
	userAlpha1 := uuid.New()
	userAlpha2 := uuid.New()

	tenantBeta := uuid.New()
	userBeta1 := uuid.New()

	// Payout belonging to Tenant Alpha, User Alpha 1
	payoutAlpha1 := uuid.New()
	_ = s.repo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  payoutAlpha1,
		TenantID:      tenantAlpha,
		TenantUserID:  userAlpha1,
		ToAddress:     "0xAlpha1Address0000000000000000000000001",
		ReceiveAmount: decimal.NewFromInt(150),
		TxHash:        "0xhashalpha1",
		Status:        contracts.WithdrawalStatusBroadcast,
		BroadcastAt:   time.Now().UTC(),
		UpdatedAt:     time.Now().UTC(),
	})

	// Payout belonging to Tenant Beta, User Beta 1
	payoutBeta1 := uuid.New()
	_ = s.repo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  payoutBeta1,
		TenantID:      tenantBeta,
		TenantUserID:  userBeta1,
		ToAddress:     "0xBeta1Address00000000000000000000000001",
		ReceiveAmount: decimal.NewFromInt(300),
		TxHash:        "0xhashbeta1",
		Status:        contracts.WithdrawalStatusConfirmed,
		BroadcastAt:   time.Now().UTC(),
		UpdatedAt:     time.Now().UTC(),
	})

	// Generate Tokens
	tokAlpha1, _ := s.keys.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID: 101, TenantID: tenantAlpha, TenantUserID: userAlpha1, Role: "F1",
	})
	tokAlpha2, _ := s.keys.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID: 102, TenantID: tenantAlpha, TenantUserID: userAlpha2, Role: "F2",
	})
	tokBeta1, _ := s.keys.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID: 201, TenantID: tenantBeta, TenantUserID: userBeta1, Role: "F1",
	})
	tokAdmin := s.keys.AdminToken(t)

	// 1. Legitimate Owner Access
	t.Run("Legitimate_Owner_Alpha1_Accesses_Own_Payout", func(t *testing.T) {
		code, body := doRequest(s.router, http.MethodGet, "/api/v1/payouts/"+payoutAlpha1.String(), tokAlpha1)
		if code != http.StatusOK {
			t.Fatalf("expected 200 OK for owner, got: %d", code)
		}
		data := body["data"].(map[string]any)
		if data["withdrawal_id"] != payoutAlpha1.String() {
			t.Errorf("expected withdrawal_id %s, got: %v", payoutAlpha1, data["withdrawal_id"])
		}
		if data["tenant_id"] != tenantAlpha.String() {
			t.Errorf("expected tenant_id %s, got: %v", tenantAlpha, data["tenant_id"])
		}
	})

	t.Run("Legitimate_Owner_Beta1_Accesses_Own_Payout", func(t *testing.T) {
		code, body := doRequest(s.router, http.MethodGet, "/api/v1/payouts/"+payoutBeta1.String(), tokBeta1)
		if code != http.StatusOK {
			t.Fatalf("expected 200 OK for owner, got: %d", code)
		}
		data := body["data"].(map[string]any)
		if data["withdrawal_id"] != payoutBeta1.String() {
			t.Errorf("expected withdrawal_id %s, got: %v", payoutBeta1, data["withdrawal_id"])
		}
	})

	// 2. Cross-Tenant IDOR Attacks
	t.Run("CrossTenant_IDOR_Beta1_Attacks_Alpha1_Payout", func(t *testing.T) {
		code, body := doRequest(s.router, http.MethodGet, "/api/v1/payouts/"+payoutAlpha1.String(), tokBeta1)
		if code != http.StatusForbidden {
			t.Fatalf("SECURITY VIOLATION: expected 403 Forbidden for cross-tenant IDOR, got: %d", code)
		}
		msg, _ := body["message"].(string)
		if msg != "access denied: you do not own this payout transaction" {
			t.Errorf("unexpected error message: %q", msg)
		}
	})

	t.Run("CrossTenant_IDOR_Alpha1_Attacks_Beta1_Payout", func(t *testing.T) {
		code, body := doRequest(s.router, http.MethodGet, "/api/v1/payouts/"+payoutBeta1.String(), tokAlpha1)
		if code != http.StatusForbidden {
			t.Fatalf("SECURITY VIOLATION: expected 403 Forbidden for cross-tenant IDOR, got: %d", code)
		}
		msg, _ := body["message"].(string)
		if msg != "access denied: you do not own this payout transaction" {
			t.Errorf("unexpected error message: %q", msg)
		}
	})

	// 3. Same-Tenant Cross-User IDOR Attacks
	t.Run("SameTenant_CrossUser_IDOR_Alpha2_Attacks_Alpha1_Payout", func(t *testing.T) {
		code, body := doRequest(s.router, http.MethodGet, "/api/v1/payouts/"+payoutAlpha1.String(), tokAlpha2)
		if code != http.StatusForbidden {
			t.Fatalf("SECURITY VIOLATION: expected 403 Forbidden for same-tenant cross-user IDOR, got: %d", code)
		}
		msg, _ := body["message"].(string)
		if msg != "access denied: you do not own this payout transaction" {
			t.Errorf("unexpected error message: %q", msg)
		}
	})

	// 4. Admin Bypass Authorization
	t.Run("Admin_Operator_Bypasses_IDOR_Alpha1", func(t *testing.T) {
		code, body := doRequest(s.router, http.MethodGet, "/api/v1/payouts/"+payoutAlpha1.String(), tokAdmin)
		if code != http.StatusOK {
			t.Fatalf("expected 200 OK for admin bypass, got: %d", code)
		}
		data := body["data"].(map[string]any)
		if data["withdrawal_id"] != payoutAlpha1.String() {
			t.Errorf("expected withdrawal_id %s, got: %v", payoutAlpha1, data["withdrawal_id"])
		}
	})

	t.Run("Admin_Operator_Bypasses_IDOR_Beta1", func(t *testing.T) {
		code, body := doRequest(s.router, http.MethodGet, "/api/v1/payouts/"+payoutBeta1.String(), tokAdmin)
		if code != http.StatusOK {
			t.Fatalf("expected 200 OK for admin bypass, got: %d", code)
		}
		data := body["data"].(map[string]any)
		if data["withdrawal_id"] != payoutBeta1.String() {
			t.Errorf("expected withdrawal_id %s, got: %v", payoutBeta1, data["withdrawal_id"])
		}
	})
}

// =========================================================================
// SECTION 2: PRIVILEGE ESCALATION ATTACKS
// =========================================================================

func TestAdversarial_PrivilegeEscalation_ClaimsSpoofing(t *testing.T) {
	s := setupRoutesTestSuite(t)
	ctx := t.Context()

	tenantID := uuid.New()
	userID := uuid.New()
	payoutID := uuid.New()

	_ = s.repo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  payoutID,
		TenantID:      tenantID,
		TenantUserID:  userID,
		ToAddress:     "0xOwner111111111111111111111111111111111111",
		ReceiveAmount: decimal.NewFromInt(50),
		Status:        contracts.WithdrawalStatusFailed,
		UpdatedAt:     time.Now().UTC(),
	})

	// Normal user token
	tokUser, _ := s.keys.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID: 1, TenantID: tenantID, TenantUserID: userID, Role: "F1",
	})

	// User trying to spoof role="admin" in UserTokenClaims
	tokSpoofedAdmin, _ := s.keys.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID: 2, TenantID: tenantID, TenantUserID: userID, Role: "admin",
	})

	// User trying to spoof role="OPERATOR"
	tokSpoofedOperator, _ := s.keys.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID: 3, TenantID: tenantID, TenantUserID: userID, Role: "OPERATOR",
	})

	// User trying to spoof role="superadmin"
	tokSpoofedSuper, _ := s.keys.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID: 4, TenantID: tenantID, TenantUserID: userID, Role: "superadmin",
	})

	t.Run("HotWalletBalance_Rejects_RegularUser", func(t *testing.T) {
		code, _ := doRequest(s.router, http.MethodGet, "/api/v1/payouts/hot-wallet/balance", tokUser)
		if code != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for regular user on hot-wallet/balance, got: %d", code)
		}
	})

	t.Run("HotWalletBalance_Rejects_RoleAdmin_In_UserToken", func(t *testing.T) {
		code, _ := doRequest(s.router, http.MethodGet, "/api/v1/payouts/hot-wallet/balance", tokSpoofedAdmin)
		if code != http.StatusForbidden {
			t.Fatalf("SECURITY VIOLATION: user with role='admin' bypassed admin middleware! Status: %d", code)
		}
	})

	t.Run("HotWalletBalance_Rejects_RoleOperator_In_UserToken", func(t *testing.T) {
		code, _ := doRequest(s.router, http.MethodGet, "/api/v1/payouts/hot-wallet/balance", tokSpoofedOperator)
		if code != http.StatusForbidden {
			t.Fatalf("SECURITY VIOLATION: user with role='OPERATOR' bypassed admin middleware! Status: %d", code)
		}
	})

	t.Run("HotWalletBalance_Rejects_RoleSuperadmin_In_UserToken", func(t *testing.T) {
		code, _ := doRequest(s.router, http.MethodGet, "/api/v1/payouts/hot-wallet/balance", tokSpoofedSuper)
		if code != http.StatusForbidden {
			t.Fatalf("SECURITY VIOLATION: user with role='superadmin' bypassed admin middleware! Status: %d", code)
		}
	})

	t.Run("RetryPayout_Rejects_Owner_Attempting_AdminRetry", func(t *testing.T) {
		// Even though user owns this payout, retry is strictly administrative!
		code, _ := doRequest(s.router, http.MethodPost, "/api/v1/payouts/"+payoutID.String()+"/retry", tokUser)
		if code != http.StatusForbidden {
			t.Fatalf("SECURITY VIOLATION: payout owner was able to trigger retry without admin token! Status: %d", code)
		}
	})

	t.Run("RetryPayout_Rejects_RoleAdmin_In_UserToken", func(t *testing.T) {
		code, _ := doRequest(s.router, http.MethodPost, "/api/v1/payouts/"+payoutID.String()+"/retry", tokSpoofedAdmin)
		if code != http.StatusForbidden {
			t.Fatalf("SECURITY VIOLATION: user with role='admin' triggered retry! Status: %d", code)
		}
	})
}

// =========================================================================
// SECTION 3: ANONYMOUS ACCESS & TOKEN CONFUSION DEFENSE
// =========================================================================

func TestAdversarial_AnonymousAndTokenConfusion(t *testing.T) {
	s := setupRoutesTestSuite(t)
	dummyID := uuid.New().String()

	// 1. Generate Refresh Tokens (Must NOT be usable as Access Tokens)
	tokUserRefresh, err := s.keys.Signer.GenerateRefreshToken(security.UserTokenClaims{
		UserID: 1, TenantID: uuid.New(), TenantUserID: uuid.New(), Role: "F1",
	})
	if err != nil {
		t.Fatalf("failed to generate user refresh token: %v", err)
	}

	tokAdminRefresh, err := s.keys.Signer.GenerateAdminRefreshToken("adm-1", "OPERATOR")
	if err != nil {
		t.Fatalf("failed to generate admin refresh token: %v", err)
	}

	// 2. Generate Expired Token
	expiredPrivKey, _ := rsa.GenerateKey(rand.Reader, security.MinRSABitLength)
	now := time.Now()
	expiredClaims := jwt.MapClaims{
		"iss":            security.DefaultKeyID,
		"user_id":        uint(1),
		"tenant_id":      uuid.New().String(),
		"tenant_user_id": uuid.New().String(),
		"role":           "F1",
		"token_type":     security.TokenTypeAccess,
		"iat":            now.Add(-2 * time.Hour).Unix(),
		"exp":            now.Add(-1 * time.Hour).Unix(),
	}
	expiredTokenObj := jwt.NewWithClaims(jwt.SigningMethodRS256, expiredClaims)
	expiredTokenObj.Header["kid"] = security.DefaultKeyID
	tokExpired, _ := expiredTokenObj.SignedString(expiredPrivKey)

	// 3. Generate Token from Untrusted / Rogue RSA Signer Key
	roguePair := jwttest.NewPair(t)
	tokRogueUser := roguePair.UserToken(t)
	tokRogueAdmin := roguePair.AdminToken(t)

	endpoints := []struct {
		name   string
		method string
		path   string
	}{
		{"GetPayoutStatus", http.MethodGet, "/api/v1/payouts/" + dummyID},
		{"GetHotWalletBalance", http.MethodGet, "/api/v1/payouts/hot-wallet/balance"},
		{"RetryPayout", http.MethodPost, "/api/v1/payouts/" + dummyID + "/retry"},
	}

	for _, ep := range endpoints {
		t.Run(ep.name+"_Missing_Authorization_Header", func(t *testing.T) {
			code, _ := doRequest(s.router, ep.method, ep.path, "")
			if code != http.StatusUnauthorized {
				t.Fatalf("expected 401 Unauthorized for missing token, got: %d", code)
			}
		})

		t.Run(ep.name+"_Empty_Bearer_Header", func(t *testing.T) {
			req := httptest.NewRequest(ep.method, ep.path, nil)
			req.Header.Set("Authorization", "Bearer ")
			rec := httptest.NewRecorder()
			s.router.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401 Unauthorized for empty bearer, got: %d", rec.Code)
			}
		})

		t.Run(ep.name+"_Garbage_String_Token", func(t *testing.T) {
			code, _ := doRequest(s.router, ep.method, ep.path, "Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.invalid.signature")
			if code != http.StatusUnauthorized {
				t.Fatalf("expected 401 Unauthorized for garbage token, got: %d", code)
			}
		})

		t.Run(ep.name+"_User_RefreshToken_Confusion", func(t *testing.T) {
			code, _ := doRequest(s.router, ep.method, ep.path, tokUserRefresh)
			if code != http.StatusUnauthorized {
				t.Fatalf("SECURITY VIOLATION: refresh token accepted on access endpoint! Status: %d", code)
			}
		})

		t.Run(ep.name+"_Admin_RefreshToken_Confusion", func(t *testing.T) {
			code, _ := doRequest(s.router, ep.method, ep.path, tokAdminRefresh)
			if code != http.StatusUnauthorized {
				t.Fatalf("SECURITY VIOLATION: admin refresh token accepted on access endpoint! Status: %d", code)
			}
		})

		t.Run(ep.name+"_Expired_Token_Rejected", func(t *testing.T) {
			code, _ := doRequest(s.router, ep.method, ep.path, tokExpired)
			if code != http.StatusUnauthorized {
				t.Fatalf("SECURITY VIOLATION: expired token accepted! Status: %d", code)
			}
		})

		t.Run(ep.name+"_Rogue_Signer_UserToken_Rejected", func(t *testing.T) {
			code, _ := doRequest(s.router, ep.method, ep.path, tokRogueUser)
			if code != http.StatusUnauthorized {
				t.Fatalf("SECURITY VIOLATION: token signed with untrusted private key accepted! Status: %d", code)
			}
		})

		t.Run(ep.name+"_Rogue_Signer_AdminToken_Rejected", func(t *testing.T) {
			code, _ := doRequest(s.router, ep.method, ep.path, tokRogueAdmin)
			if code != http.StatusUnauthorized {
				t.Fatalf("SECURITY VIOLATION: admin token signed with untrusted private key accepted! Status: %d", code)
			}
		})
	}
}

// =========================================================================
// SECTION 4: PUBLIC PROBES & HEALTH ENDPOINTS
// =========================================================================

func TestAdversarial_PublicHealthProbes(t *testing.T) {
	s := setupRoutesTestSuite(t)

	probePaths := []string{
		"/health",
		"/api/v1/health",
		"/api/v1/payouts/health",
	}

	for _, path := range probePaths {
		t.Run("PublicProbe_"+path, func(t *testing.T) {
			// No token provided -> MUST be 200 OK
			code, body := doRequest(s.router, http.MethodGet, path, "")
			if code != http.StatusOK {
				t.Fatalf("expected 200 OK on public probe %s, got: %d", path, code)
			}

			data, ok := body["data"].(map[string]any)
			if !ok {
				t.Fatalf("health response missing 'data' object on %s", path)
			}

			if data["service"] != "payout-svc" {
				t.Errorf("expected service 'payout-svc', got: %v", data["service"])
			}
			if data["status"] != "UP" {
				t.Errorf("expected status 'UP', got: %v", data["status"])
			}
			if data["chain_mode"] != "mock" {
				t.Errorf("expected chain_mode 'mock', got: %v", data["chain_mode"])
			}
			if _, ok := data["tracked_payout"]; !ok {
				t.Errorf("expected tracked_payout field in health data")
			}
		})
	}
}

// =========================================================================
// SECTION 5: ERROR STATUS MAPPING & STATE MACHINE CONFLICTS
// =========================================================================

func TestAdversarial_ErrorStatusMapping(t *testing.T) {
	s := setupRoutesTestSuite(t)
	ctx := t.Context()

	tenantID := uuid.New()
	userID := uuid.New()

	// 1. Confirmed Payout
	payoutConfirmed := uuid.New()
	_ = s.repo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  payoutConfirmed,
		TenantID:      tenantID,
		TenantUserID:  userID,
		ToAddress:     "0xConfirmedRecipient",
		ReceiveAmount: decimal.NewFromInt(100),
		Status:        contracts.WithdrawalStatusConfirmed,
		UpdatedAt:     time.Now().UTC(),
	})

	// 2. Broadcast Payout (In flight)
	payoutBroadcast := uuid.New()
	_ = s.repo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  payoutBroadcast,
		TenantID:      tenantID,
		TenantUserID:  userID,
		ToAddress:     "0xBroadcastRecipient",
		ReceiveAmount: decimal.NewFromInt(75),
		Status:        contracts.WithdrawalStatusBroadcast,
		UpdatedAt:     time.Now().UTC(),
	})

	// 3. NeedsReview Payout (Eligible for retry)
	payoutNeedsReview := uuid.New()
	_ = s.repo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  payoutNeedsReview,
		TenantID:      tenantID,
		TenantUserID:  userID,
		ToAddress:     "0xNeedsReviewRecipient",
		ReceiveAmount: decimal.NewFromInt(50),
		Status:        contracts.WithdrawalStatusNeedsReview,
		UpdatedAt:     time.Now().UTC(),
	})

	// 4. Failed Payout (Eligible for retry)
	payoutFailed := uuid.New()
	_ = s.repo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  payoutFailed,
		TenantID:      tenantID,
		TenantUserID:  userID,
		ToAddress:     "0xFailedRecipient",
		ReceiveAmount: decimal.NewFromInt(25),
		Status:        contracts.WithdrawalStatusFailed,
		UpdatedAt:     time.Now().UTC(),
	})

	adminTok := s.keys.AdminToken(t)
	userTok, _ := s.keys.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID: 1, TenantID: tenantID, TenantUserID: userID, Role: "F1",
	})

	t.Run("GetPayoutStatus_NonExistentUUID_Returns_404_NotFound", func(t *testing.T) {
		nonExistentID := uuid.New().String()
		code, _ := doRequest(s.router, http.MethodGet, "/api/v1/payouts/"+nonExistentID, userTok)
		if code != http.StatusNotFound {
			t.Fatalf("expected 404 Not Found for non-existent payout, got: %d", code)
		}

		codeAdmin, _ := doRequest(s.router, http.MethodGet, "/api/v1/payouts/"+nonExistentID, adminTok)
		if codeAdmin != http.StatusNotFound {
			t.Fatalf("expected 404 Not Found for admin on non-existent payout, got: %d", codeAdmin)
		}
	})

	t.Run("GetPayoutStatus_InvalidUUID_Returns_400_BadRequest", func(t *testing.T) {
		badUUIDs := []string{
			"12345",
			"not-a-uuid",
			"xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx",
			"00000000-0000-0000-0000-00000000000g",
			"%00",
		}
		for _, bad := range badUUIDs {
			code, _ := doRequest(s.router, http.MethodGet, "/api/v1/payouts/"+bad, userTok)
			if code != http.StatusBadRequest {
				t.Errorf("expected 400 Bad Request for %q, got: %d", bad, code)
			}
		}
	})

	t.Run("GetPayoutStatus_PathTraversal_RejectedSafely", func(t *testing.T) {
		code, _ := doRequest(s.router, http.MethodGet, "/api/v1/payouts/../admin", userTok)
		if code == http.StatusOK {
			t.Fatalf("path traversal should never return 200 OK")
		}
	})

	t.Run("RetryPayout_NonExistentUUID_Returns_404_NotFound", func(t *testing.T) {
		nonExistentID := uuid.New().String()
		code, _ := doRequest(s.router, http.MethodPost, "/api/v1/payouts/"+nonExistentID+"/retry", adminTok)
		if code != http.StatusNotFound {
			t.Fatalf("expected 404 Not Found for retrying non-existent payout, got: %d", code)
		}
	})

	t.Run("RetryPayout_ConfirmedPayout_Returns_400_BadRequest", func(t *testing.T) {
		code, body := doRequest(s.router, http.MethodPost, "/api/v1/payouts/"+payoutConfirmed.String()+"/retry", adminTok)
		if code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request when retrying confirmed payout, got: %d", code)
		}
		msg, _ := body["message"].(string)
		if msg == "" {
			t.Errorf("expected error message describing why retry is forbidden")
		}
	})

	t.Run("RetryPayout_BroadcastPayout_Returns_400_BadRequest", func(t *testing.T) {
		code, body := doRequest(s.router, http.MethodPost, "/api/v1/payouts/"+payoutBroadcast.String()+"/retry", adminTok)
		if code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request when retrying broadcasting payout, got: %d", code)
		}
		msg, _ := body["message"].(string)
		if msg == "" {
			t.Errorf("expected error message describing why retry is forbidden")
		}
	})

	t.Run("RetryPayout_NeedsReview_Succeeds_200_OK", func(t *testing.T) {
		code, body := doRequest(s.router, http.MethodPost, "/api/v1/payouts/"+payoutNeedsReview.String()+"/retry", adminTok)
		if code != http.StatusOK {
			t.Fatalf("expected 200 OK for retrying NEEDS_REVIEW payout, got: %d", code)
		}
		data := body["data"].(map[string]any)
		if data["withdrawal_id"] != payoutNeedsReview.String() {
			t.Errorf("expected withdrawal_id %s, got: %v", payoutNeedsReview, data["withdrawal_id"])
		}
		if data["status"] != contracts.WithdrawalStatusBroadcast {
			t.Errorf("expected status BROADCAST, got: %v", data["status"])
		}
	})

	t.Run("RetryPayout_Failed_Succeeds_200_OK", func(t *testing.T) {
		code, body := doRequest(s.router, http.MethodPost, "/api/v1/payouts/"+payoutFailed.String()+"/retry", adminTok)
		if code != http.StatusOK {
			t.Fatalf("expected 200 OK for retrying FAILED payout, got: %d", code)
		}
		data := body["data"].(map[string]any)
		if data["withdrawal_id"] != payoutFailed.String() {
			t.Errorf("expected withdrawal_id %s, got: %v", payoutFailed, data["withdrawal_id"])
		}
		if data["status"] != contracts.WithdrawalStatusBroadcast {
			t.Errorf("expected status BROADCAST, got: %v", data["status"])
		}
	})
}

// =========================================================================
// SECTION 6: MASSIVE CONCURRENT IDOR ADVERSARIAL STRESS TEST
// =========================================================================

func TestAdversarial_ConcurrentIDOR_MassiveContention(t *testing.T) {
	s := setupRoutesTestSuite(t)
	ctx := t.Context()

	// Target victim payout belonging to Victim Tenant and Victim User
	victimTenant := uuid.New()
	victimUser := uuid.New()
	victimPayoutID := uuid.New()

	_ = s.repo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  victimPayoutID,
		TenantID:      victimTenant,
		TenantUserID:  victimUser,
		ToAddress:     "0xVictimAddress99999999999999999999999999",
		ReceiveAmount: decimal.NewFromInt(1000000), // High-value target
		TxHash:        "0xvictimtxhash",
		Status:        contracts.WithdrawalStatusBroadcast,
		UpdatedAt:     time.Now().UTC(),
	})

	// Pre-generate 100 attacker tokens:
	// - 50 from different tenants (Cross-Tenant IDOR)
	// - 50 from the SAME tenant but different users (Same-Tenant Cross-User IDOR)
	const numAttackers = 100
	attackerTokens := make([]string, numAttackers)
	for i := 0; i < 50; i++ {
		tok, err := s.keys.Signer.GenerateAccessToken(security.UserTokenClaims{
			UserID:       uint(1000 + i),
			TenantID:     uuid.New(), // Random other tenant
			TenantUserID: uuid.New(),
			Role:         "F1",
		})
		if err != nil {
			t.Fatalf("failed to generate token: %v", err)
		}
		attackerTokens[i] = tok
	}
	for i := 50; i < 100; i++ {
		tok, err := s.keys.Signer.GenerateAccessToken(security.UserTokenClaims{
			UserID:       uint(1000 + i),
			TenantID:     victimTenant, // Same tenant, but different user
			TenantUserID: uuid.New(),
			Role:         "F2",
		})
		if err != nil {
			t.Fatalf("failed to generate token: %v", err)
		}
		attackerTokens[i] = tok
	}

	startGate := make(chan struct{})
	var wg sync.WaitGroup
	statusCodes := make([]int, numAttackers)

	for i := 0; i < numAttackers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startGate
			code, _ := doRequest(s.router, http.MethodGet, "/api/v1/payouts/"+victimPayoutID.String(), attackerTokens[idx])
			statusCodes[idx] = code
		}(i)
	}

	close(startGate)
	wg.Wait()

	// Verify that ALL 100 attackers were blocked with 403 Forbidden
	for i, code := range statusCodes {
		if code != http.StatusForbidden {
			t.Fatalf("ATTACK SUCCEEDED: attacker %d got status %d, expected 403 Forbidden!", i, code)
		}
	}
}
