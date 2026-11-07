package http_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/repository"
)

// CustomDBError models an arbitrary infrastructure error type
type CustomDBError struct {
	Code    int
	Message string
}

func (e *CustomDBError) Error() string {
	return fmt.Sprintf("custom db error [%d]: %s", e.Code, e.Message)
}

// =========================================================================
// CHALLENGE 1: HTTP 500 INJECTION & NOT-FOUND MAPPING
// =========================================================================

func TestAdversarial_HTTP500_Injection_And_NotFound_Mapping(t *testing.T) {
	s := setupRoutesTestSuite(t)
	ctx := t.Context()

	tenantID := uuid.New()
	userID := uuid.New()
	payoutID := uuid.New()

	_ = s.repo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  payoutID,
		TenantID:      tenantID,
		TenantUserID:  userID,
		ToAddress:     "0xOwnerAddress12345678901234567890123456",
		ReceiveAmount: decimal.NewFromInt(100),
		Status:        contracts.WithdrawalStatusBroadcast,
		BroadcastAt:   time.Now().UTC(),
		UpdatedAt:     time.Now().UTC(),
	})

	ownerTok, err := s.keys.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID: 1, TenantID: tenantID, TenantUserID: userID, Role: "F1",
	})
	if err != nil {
		t.Fatalf("failed to generate owner token: %v", err)
	}

	adminTok := s.keys.AdminToken(t)
	path := "/api/v1/payouts/" + payoutID.String()

	// 1. Injected errors that MUST produce HTTP 500 (NOT HTTP 404)
	errCases := []struct {
		name        string
		injectedErr error
	}{
		{"Generic db connection lost", errors.New("db connection lost")},
		{"Postgres connection reset", errors.New("simulated postgres connection reset")},
		{"Wrapped syscall ECONNREFUSED", fmt.Errorf("network error: %w", syscall.ECONNREFUSED)},
		{"Context DeadlineExceeded", context.DeadlineExceeded},
		{"Context Canceled", context.Canceled},
		{"Custom struct error", &CustomDBError{Code: 50001, Message: "disk full"}},
		{"Arbitrary driver panic message", errors.New("unexpected EOF in driver wire protocol")},
	}

	for _, tc := range errCases {
		t.Run("500_Injection_"+tc.name, func(t *testing.T) {
			s.repo.SetFindByIDError(tc.injectedErr)
			defer s.repo.SetFindByIDError(nil)

			// Owner query
			codeOwner, bodyOwner := doRequest(s.router, http.MethodGet, path, ownerTok)
			if codeOwner != http.StatusInternalServerError {
				t.Fatalf("FAILED: expected HTTP 500 for %s, got HTTP %d", tc.name, codeOwner)
			}
			if bodyOwner["message"] != "failed to query payout transaction" {
				t.Errorf("expected message 'failed to query payout transaction', got: %v", bodyOwner["message"])
			}

			// Admin query under same DB failure
			codeAdmin, bodyAdmin := doRequest(s.router, http.MethodGet, path, adminTok)
			if codeAdmin != http.StatusInternalServerError {
				t.Fatalf("FAILED: expected HTTP 500 for admin under %s, got HTTP %d", tc.name, codeAdmin)
			}
			if bodyAdmin["message"] != "failed to query payout transaction" {
				t.Errorf("expected message 'failed to query payout transaction', got: %v", bodyAdmin["message"])
			}
		})
	}

	// 2. Repository ErrPayoutNotFound MUST produce HTTP 404 (NOT 500)
	t.Run("404_Direct_ErrPayoutNotFound", func(t *testing.T) {
		s.repo.SetFindByIDError(repository.ErrPayoutNotFound)
		defer s.repo.SetFindByIDError(nil)

		code, body := doRequest(s.router, http.MethodGet, path, ownerTok)
		if code != http.StatusNotFound {
			t.Fatalf("FAILED: expected HTTP 404 for ErrPayoutNotFound, got HTTP %d", code)
		}
		if body["message"] != "payout transaction not found" {
			t.Errorf("expected message 'payout transaction not found', got: %v", body["message"])
		}
	})

	t.Run("404_Wrapped_ErrPayoutNotFound", func(t *testing.T) {
		wrapped := fmt.Errorf("database query: %w", fmt.Errorf("row scan error: %w", repository.ErrPayoutNotFound))
		s.repo.SetFindByIDError(wrapped)
		defer s.repo.SetFindByIDError(nil)

		code, body := doRequest(s.router, http.MethodGet, path, ownerTok)
		if code != http.StatusNotFound {
			t.Fatalf("FAILED: expected HTTP 404 for wrapped ErrPayoutNotFound, got HTTP %d", code)
		}
		if body["message"] != "payout transaction not found" {
			t.Errorf("expected message 'payout transaction not found', got: %v", body["message"])
		}
	})
}

// =========================================================================
// CHALLENGE 2: IDOR & ROLE AUTHORIZATION MATRIX
// =========================================================================

func TestAdversarial_IDOR_And_RoleAuthorization_Matrix(t *testing.T) {
	s := setupRoutesTestSuite(t)
	ctx := t.Context()

	tenant1 := uuid.New()
	user1A := uuid.New()
	user1B := uuid.New()

	tenant2 := uuid.New()
	user2A := uuid.New()

	payout1A := uuid.New()
	_ = s.repo.Create(ctx, &entity.TrackedPayout{
		WithdrawalID:  payout1A,
		TenantID:      tenant1,
		TenantUserID:  user1A,
		ToAddress:     "0xTenant1User1AAddress00000000000000000001",
		ReceiveAmount: decimal.NewFromInt(500),
		TxHash:        "0x1a_hash",
		Status:        contracts.WithdrawalStatusBroadcast,
		BroadcastAt:   time.Now().UTC(),
		UpdatedAt:     time.Now().UTC(),
	})

	tok1A, _ := s.keys.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID: 11, TenantID: tenant1, TenantUserID: user1A, Role: "F1",
	})
	tok1B, _ := s.keys.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID: 12, TenantID: tenant1, TenantUserID: user1B, Role: "F2",
	})
	tok2A, _ := s.keys.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID: 21, TenantID: tenant2, TenantUserID: user2A, Role: "F1",
	})
	tokAdmin := s.keys.AdminToken(t)

	payoutPath := "/api/v1/payouts/" + payout1A.String()
	balancePath := "/api/v1/payouts/hot-wallet/balance"
	retryPath := "/api/v1/payouts/" + payout1A.String() + "/retry"

	// 1. Cross-tenant access -> MUST be 403 Forbidden
	t.Run("IDOR_CrossTenant_403Forbidden", func(t *testing.T) {
		code, body := doRequest(s.router, http.MethodGet, payoutPath, tok2A)
		if code != http.StatusForbidden {
			t.Fatalf("SECURITY FLAW: cross-tenant access got HTTP %d, expected 403 Forbidden", code)
		}
		if body["message"] != "access denied: you do not own this payout transaction" {
			t.Errorf("unexpected message: %v", body["message"])
		}
	})

	// 2. Same-tenant cross-user access -> MUST be 403 Forbidden
	t.Run("IDOR_SameTenant_CrossUser_403Forbidden", func(t *testing.T) {
		code, body := doRequest(s.router, http.MethodGet, payoutPath, tok1B)
		if code != http.StatusForbidden {
			t.Fatalf("SECURITY FLAW: same-tenant cross-user access got HTTP %d, expected 403 Forbidden", code)
		}
		if body["message"] != "access denied: you do not own this payout transaction" {
			t.Errorf("unexpected message: %v", body["message"])
		}
	})

	// 3. Legitimate user access -> MUST be 200 OK
	t.Run("IDOR_LegitimateOwner_200OK", func(t *testing.T) {
		code, body := doRequest(s.router, http.MethodGet, payoutPath, tok1A)
		if code != http.StatusOK {
			t.Fatalf("FAILED: legitimate owner got HTTP %d, expected 200 OK", code)
		}
		data := body["data"].(map[string]any)
		if data["withdrawal_id"] != payout1A.String() {
			t.Errorf("expected withdrawal_id %s, got: %v", payout1A, data["withdrawal_id"])
		}
	})

	// 4. Admin access -> MUST be 200 OK
	t.Run("IDOR_Admin_Bypass_200OK", func(t *testing.T) {
		code, body := doRequest(s.router, http.MethodGet, payoutPath, tokAdmin)
		if code != http.StatusOK {
			t.Fatalf("FAILED: admin access got HTTP %d, expected 200 OK", code)
		}
		data := body["data"].(map[string]any)
		if data["withdrawal_id"] != payout1A.String() {
			t.Errorf("expected withdrawal_id %s, got: %v", payout1A, data["withdrawal_id"])
		}
	})

	// 5. Non-admin accessing sensitive endpoints -> MUST be 403 Forbidden
	t.Run("NonAdmin_HotWalletBalance_403Forbidden", func(t *testing.T) {
		for _, tok := range []string{tok1A, tok1B, tok2A} {
			code, _ := doRequest(s.router, http.MethodGet, balancePath, tok)
			if code != http.StatusForbidden {
				t.Fatalf("SECURITY FLAW: non-admin accessed /hot-wallet/balance with HTTP %d", code)
			}
		}
	})

	t.Run("NonAdmin_RetryPayout_403Forbidden", func(t *testing.T) {
		for _, tok := range []string{tok1A, tok1B, tok2A} {
			code, _ := doRequest(s.router, http.MethodPost, retryPath, tok)
			if code != http.StatusForbidden {
				t.Fatalf("SECURITY FLAW: non-admin accessed /:id/retry with HTTP %d", code)
			}
		}
	})

	// 6. Admin accessing sensitive endpoints
	t.Run("Admin_HotWalletBalance_200OK", func(t *testing.T) {
		code, body := doRequest(s.router, http.MethodGet, balancePath, tokAdmin)
		if code != http.StatusOK {
			t.Fatalf("FAILED: admin got HTTP %d on /hot-wallet/balance, expected 200 OK", code)
		}
		data := body["data"].(map[string]any)
		if data["network"] != "BNB Smart Chain (BEP-20)" {
			t.Errorf("unexpected network in response: %v", data["network"])
		}
	})

	// 7. Defense in Depth: Nil UUIDs are rejected at JWT extraction with 401 Unauthorized
	t.Run("IDOR_NilTenant_In_CallerToken_401Unauthorized", func(t *testing.T) {
		tokNilTenant, _ := s.keys.Signer.GenerateAccessToken(security.UserTokenClaims{
			UserID: 999, TenantID: uuid.Nil, TenantUserID: user1A, Role: "F1",
		})
		code, _ := doRequest(s.router, http.MethodGet, payoutPath, tokNilTenant)
		if code != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized for nil tenantID, got %d", code)
		}
	})

	t.Run("IDOR_NilUser_In_CallerToken_401Unauthorized", func(t *testing.T) {
		tokNilUser, _ := s.keys.Signer.GenerateAccessToken(security.UserTokenClaims{
			UserID: 998, TenantID: tenant1, TenantUserID: uuid.Nil, Role: "F1",
		})
		code, _ := doRequest(s.router, http.MethodGet, payoutPath, tokNilUser)
		if code != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized for nil tenantUserID, got %d", code)
		}
	})

	t.Run("IDOR_BothNil_In_CallerToken_401Unauthorized", func(t *testing.T) {
		tokAllNil, _ := s.keys.Signer.GenerateAccessToken(security.UserTokenClaims{
			UserID: 997, TenantID: uuid.Nil, TenantUserID: uuid.Nil, Role: "F1",
		})
		code, _ := doRequest(s.router, http.MethodGet, payoutPath, tokAllNil)
		if code != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized for all nil claims, got %d", code)
		}
	})
}
