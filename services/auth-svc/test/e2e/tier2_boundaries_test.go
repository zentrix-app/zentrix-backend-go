package e2e

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"golang.org/x/crypto/bcrypt"
)

// Tier 2: Boundary & Corner Cases (>=5 test cases per feature across 10 features = 50 test cases)

// ---------------------------------------------------------------------------
// 1. Boundary: Login
// ---------------------------------------------------------------------------
func TestTier2_Login_Boundaries(t *testing.T) {
	env := NewTestEnv(t)

	// Seed an admin with special characters in password
	adminEmail := "boundary-admin@zentrix.app"
	unicodePass := "P@ss🔑wörd_123!_测试"
	h, _ := bcrypt.GenerateFromPassword([]byte(unicodePass), bcrypt.DefaultCost)
	adminID := uuid.New()
	env.Store.Admins[adminID] = &entity.Admin{
		ID:           adminID,
		Email:        adminEmail,
		PasswordHash: string(h),
		Role:         "OPERATOR",
		Status:       entity.AdminStatusActive,
	}

	// Case 1.1: Empty JSON body
	t.Run("1.1_EmptyJSONBody_BadRequest", func(t *testing.T) {
		resp, err := env.PostJSON("/api/v1/auth/login", "{}", nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d", resp.StatusCode)
		}
	})

	// Case 1.2: Whitespace-only email
	t.Run("1.2_WhitespaceOnlyEmail_BadRequest", func(t *testing.T) {
		body := dto.LoginRequest{Email: "    ", Password: "SomePassword123!"}
		resp, err := env.PostJSON("/api/v1/auth/login", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request for whitespace email, got %d", resp.StatusCode)
		}
	})

	// Case 1.3: SQL Injection payload in email field
	t.Run("1.3_SQLInjectionPayload_HandledSafely", func(t *testing.T) {
		body := dto.LoginRequest{Email: "' OR '1'='1' --", Password: "SomePassword!"}
		resp, err := env.PostJSON("/api/v1/auth/login", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		// Must not crash or return 500 DB error
		if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 or 401 for SQL injection, got %d", resp.StatusCode)
		}
	})

	// Case 1.4: Max payload (>64KB large payload)
	t.Run("1.4_MaxPayloadSize_HandledCleanly", func(t *testing.T) {
		largeEmail := strings.Repeat("A", 70000) + "@example.com"
		body := dto.LoginRequest{Email: largeEmail, Password: "Password123!"}
		resp, err := env.PostJSON("/api/v1/auth/login", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		// Server should handle large body without panicking
		if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("unexpected status for oversized payload: %d", resp.StatusCode)
		}
	})

	// Case 1.5: Unicode and emoji in password
	t.Run("1.5_UnicodeAndEmojiPassword_Success", func(t *testing.T) {
		body := dto.LoginRequest{Email: adminEmail, Password: unicodePass}
		resp, err := env.PostJSON("/api/v1/auth/login", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK for unicode password, got %d", resp.StatusCode)
		}
	})
}

// ---------------------------------------------------------------------------
// 2. Boundary: AdminLogin
// ---------------------------------------------------------------------------
func TestTier2_AdminLogin_Boundaries(t *testing.T) {
	env := NewTestEnv(t)

	// Seed admin with complex email
	adminEmail := "admin+ops-audit%40@domain.co.uk"
	adminPass := "SecureAdminPass#1"
	h, _ := bcrypt.GenerateFromPassword([]byte(adminPass), bcrypt.DefaultCost)
	adminID := uuid.New()
	env.Store.Admins[adminID] = &entity.Admin{
		ID:           adminID,
		Email:        adminEmail,
		PasswordHash: string(h),
		Role:         "OPERATOR",
		Status:       entity.AdminStatusActive,
	}

	// Case 2.1: Empty JSON body
	t.Run("2.1_EmptyJSONBody_BadRequest", func(t *testing.T) {
		resp, err := env.PostJSON("/api/v1/auth/admin/login", "{}", nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d", resp.StatusCode)
		}
	})

	// Case 2.2: Missing password field
	t.Run("2.2_MissingPasswordField_BadRequest", func(t *testing.T) {
		resp, err := env.PostJSON("/api/v1/auth/admin/login", `{"email":"admin@example.com"}`, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d", resp.StatusCode)
		}
	})

	// Case 2.3: SQL Injection payload in password field
	t.Run("2.3_SQLInjectionInPassword_HandledSafely", func(t *testing.T) {
		body := dto.AdminLoginRequest{Email: adminEmail, Password: "'; DROP TABLE admins; --"}
		resp, err := env.PostJSON("/api/v1/auth/admin/login", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized, got %d", resp.StatusCode)
		}
	})

	// Case 2.4: Extreme length email (2000+ characters)
	t.Run("2.4_ExtremeLengthEmail_HandledSafely", func(t *testing.T) {
		body := dto.AdminLoginRequest{Email: strings.Repeat("x", 2500) + "@domain.com", Password: "Pass"}
		resp, err := env.PostJSON("/api/v1/auth/admin/login", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400/401 for extreme length email, got %d", resp.StatusCode)
		}
	})

	// Case 2.5: Special characters in email
	t.Run("2.5_SpecialCharactersEmail_Success", func(t *testing.T) {
		body := dto.AdminLoginRequest{Email: adminEmail, Password: adminPass}
		resp, err := env.PostJSON("/api/v1/auth/admin/login", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK for special char email, got %d", resp.StatusCode)
		}
	})
}

// ---------------------------------------------------------------------------
// 3. Boundary: SSOAuthorize
// ---------------------------------------------------------------------------
func TestTier2_SSOAuthorize_Boundaries(t *testing.T) {
	env := NewTestEnv(t)

	// Case 3.1: Empty JSON body
	t.Run("3.1_EmptyJSONBody_BadRequest", func(t *testing.T) {
		resp, err := env.PostJSON("/api/v1/auth/sso/authorize", "{}", nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d", resp.StatusCode)
		}
	})

	// Case 3.2: Missing redirect_uri
	t.Run("3.2_MissingRedirectURI_BadRequest", func(t *testing.T) {
		resp, err := env.PostJSON("/api/v1/auth/sso/authorize", `{"tenant_code":"exness"}`, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d", resp.StatusCode)
		}
	})

	// Case 3.3: Missing tenant_code
	t.Run("3.3_MissingTenantCode_BadRequest", func(t *testing.T) {
		resp, err := env.PostJSON("/api/v1/auth/sso/authorize", `{"redirect_uri":"https://portal.zentrix.app/callback"}`, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d", resp.StatusCode)
		}
	})

	// Case 3.4: Path traversal in redirect_uri
	t.Run("3.4_PathTraversalInRedirectURI_BadRequest", func(t *testing.T) {
		body := dto.SSOAuthorizeRequest{
			TenantCode:  "exness",
			RedirectURI: "https://portal.zentrix.app/callback/../../evil",
		}
		resp, err := env.PostJSON("/api/v1/auth/sso/authorize", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request for unapproved redirect path, got %d", resp.StatusCode)
		}
	})

	// Case 3.5: Unicode / non-ASCII tenant code
	t.Run("3.5_UnicodeTenantCode_HandledSafely", func(t *testing.T) {
		body := dto.SSOAuthorizeRequest{
			TenantCode:  "ténant_123_🔥",
			RedirectURI: "https://portal.zentrix.app/callback",
		}
		resp, err := env.PostJSON("/api/v1/auth/sso/authorize", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode == http.StatusOK {
			t.Fatalf("expected error for non-existent unicode tenant, got 200 OK")
		}
	})
}

// ---------------------------------------------------------------------------
// 4. Boundary: SSOCallback
// ---------------------------------------------------------------------------
func TestTier2_SSOCallback_Boundaries(t *testing.T) {
	env := NewTestEnv(t)

	// Case 4.1: Empty JSON body
	t.Run("4.1_EmptyJSONBody_BadRequest", func(t *testing.T) {
		resp, err := env.PostJSON("/api/v1/auth/sso/callback", "{}", nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d", resp.StatusCode)
		}
	})

	// Case 4.2: Missing code field
	t.Run("4.2_MissingCodeField_BadRequest", func(t *testing.T) {
		body := dto.SSOLoginRequest{
			TenantCode:  "exness",
			State:       "some-state",
			LoginTicket: "some-ticket",
		}
		resp, err := env.PostJSON("/api/v1/auth/sso/callback", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request when missing code, got %d", resp.StatusCode)
		}
	})

	// Case 4.3: Tampered login ticket ciphertext
	t.Run("4.3_TamperedTicketCiphertext_Unauthorized", func(t *testing.T) {
		body := dto.SSOLoginRequest{
			TenantCode:  "exness",
			Code:        "auth-code",
			State:       "state-val",
			LoginTicket: "invalid.corrupted.base64.cipher.payload",
		}
		resp, err := env.PostJSON("/api/v1/auth/sso/callback", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized for tampered ticket, got %d", resp.StatusCode)
		}
	})

	// Case 4.4: Expired login ticket
	t.Run("4.4_ExpiredTicket_Unauthorized", func(t *testing.T) {
		// Create expired ticket payload
		expiredPayload, _ := env.TicketCipher.EncryptWithAAD([]byte(`{"tid":"00000000-0000-0000-0000-00000000e001","st":"st","cv":"cv","ru":"https://portal.zentrix.app/callback","exp":1000}`), e2eTicketAAD)
		body := dto.SSOLoginRequest{
			TenantCode:  "exness",
			Code:        "code-1",
			State:       "st",
			LoginTicket: expiredPayload,
		}
		resp, err := env.PostJSON("/api/v1/auth/sso/callback", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized for expired ticket, got %d", resp.StatusCode)
		}
	})

	// Case 4.5: Huge garbage code
	t.Run("4.5_HugeGarbageCode_HandledSafely", func(t *testing.T) {
		body := dto.SSOLoginRequest{
			TenantCode:  "exness",
			Code:        strings.Repeat("G", 15000),
			State:       "st",
			LoginTicket: "invalid-ticket",
		}
		resp, err := env.PostJSON("/api/v1/auth/sso/callback", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400/401 for garbage code, got %d", resp.StatusCode)
		}
	})
}

// ---------------------------------------------------------------------------
// 5. Boundary: RefreshToken
// ---------------------------------------------------------------------------
func TestTier2_RefreshToken_Boundaries(t *testing.T) {
	env := NewTestEnv(t)

	// Case 5.1: Empty JSON body
	t.Run("5.1_EmptyJSONBody_BadRequest", func(t *testing.T) {
		resp, err := env.PostJSON("/api/v1/auth/token/refresh", "{}", nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d", resp.StatusCode)
		}
	})

	// Case 5.2: Whitespace-only refresh token
	t.Run("5.2_WhitespaceRefreshToken_BadRequest", func(t *testing.T) {
		body := dto.RefreshTokenRequest{RefreshToken: "      "}
		resp, err := env.PostJSON("/api/v1/auth/token/refresh", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request for whitespace token, got %d", resp.StatusCode)
		}
	})

	// Case 5.3: Truncated JWT string
	t.Run("5.3_TruncatedJWT_Unauthorized", func(t *testing.T) {
		body := dto.RefreshTokenRequest{RefreshToken: "eyJhbGciOiJSUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0In0"}
		resp, err := env.PostJSON("/api/v1/auth/token/refresh", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized for truncated JWT, got %d", resp.StatusCode)
		}
	})

	// Case 5.4: Expired refresh token
	t.Run("5.4_ExpiredRefreshToken_Unauthorized", func(t *testing.T) {
		// Build an expired JWT
		expiredJWTManager, _ := security.NewJWTManager(security.JWTConfig{
			PrivateKeyPEM: env.PrivateKeyPEM,
			KeyID:         jwttest.KeyID,
			RefreshExpiry: -1 * time.Hour, // expired
		})
		expiredToken, _ := expiredJWTManager.GenerateRefreshToken(security.UserTokenClaims{
			UserID:       101,
			TenantID:     uuid.New(),
			TenantUserID: uuid.New(),
			Role:         "F2",
		})

		body := dto.RefreshTokenRequest{RefreshToken: expiredToken}
		resp, err := env.PostJSON("/api/v1/auth/token/refresh", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized for expired refresh token, got %d", resp.StatusCode)
		}
	})

	// Case 5.5: Non-JWT random binary garbage
	t.Run("5.5_RandomBinaryGarbage_Unauthorized", func(t *testing.T) {
		body := dto.RefreshTokenRequest{RefreshToken: "!!--==not-a-jwt-at-all==--!!"}
		resp, err := env.PostJSON("/api/v1/auth/token/refresh", body, nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized for garbage refresh token, got %d", resp.StatusCode)
		}
	})
}

// ---------------------------------------------------------------------------
// 6. Boundary: Logout
// ---------------------------------------------------------------------------
func TestTier2_Logout_Boundaries(t *testing.T) {
	env := NewTestEnv(t)

	// Case 6.1: Empty JSON body
	t.Run("6.1_EmptyJSONBody_HandledSafely", func(t *testing.T) {
		resp, err := env.PostJSON("/api/v1/auth/logout", "{}", nil)
		if err != nil {
			t.Fatalf("logout failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
	})

	// Case 6.2: Malformed Authorization header scheme
	t.Run("6.2_MalformedAuthHeaderScheme_HandledSafely", func(t *testing.T) {
		headers := map[string]string{"Authorization": "Basic dXNlcjpwYXNz"}
		resp, err := env.PostJSON("/api/v1/auth/logout", "{}", headers)
		if err != nil {
			t.Fatalf("logout failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
	})

	// Case 6.3: Large payload in logout body
	t.Run("6.3_LargePayload_HandledSafely", func(t *testing.T) {
		largeBody := map[string]string{"token": strings.Repeat("A", 10000)}
		resp, err := env.PostJSON("/api/v1/auth/logout", largeBody, nil)
		if err != nil {
			t.Fatalf("logout failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
	})

	// Case 6.4: Non-existent token string
	t.Run("6.4_NonExistentToken_Success", func(t *testing.T) {
		body := map[string]string{"token": "ghost-token-never-issued"}
		resp, err := env.PostJSON("/api/v1/auth/logout", body, nil)
		if err != nil {
			t.Fatalf("logout failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
	})

	// Case 6.5: Unicode characters in token field
	t.Run("6.5_UnicodeInToken_Success", func(t *testing.T) {
		body := map[string]string{"token": "tøken_🔑_unicøde"}
		resp, err := env.PostJSON("/api/v1/auth/logout", body, nil)
		if err != nil {
			t.Fatalf("logout failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
	})
}

// ---------------------------------------------------------------------------
// 7. Boundary: RevokeToken
// ---------------------------------------------------------------------------
func TestTier2_RevokeToken_Boundaries(t *testing.T) {
	env := NewTestEnv(t)

	// Case 7.1: Empty JSON body rejection
	t.Run("7.1_EmptyJSONBody_BadRequest", func(t *testing.T) {
		resp, err := env.PostJSON("/api/v1/auth/token/revoke", "{}", nil)
		if err != nil {
			t.Fatalf("revoke failed: %v", err)
		}
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d", resp.StatusCode)
		}
	})

	// Case 7.2: Whitespace-only token
	t.Run("7.2_WhitespaceOnlyToken_BadRequest", func(t *testing.T) {
		body := map[string]string{"token": "    "}
		resp, err := env.PostJSON("/api/v1/auth/token/revoke", body, nil)
		if err != nil {
			t.Fatalf("revoke failed: %v", err)
		}
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request for whitespace token, got %d", resp.StatusCode)
		}
	})

	// Case 7.3: Unknown token_type_hint (RFC 7009 specifies unknown hint must be ignored)
	t.Run("7.3_UnknownTokenTypeHint_IgnoredPerRFC7009", func(t *testing.T) {
		body := map[string]string{"token": "any-valid-token", "token_type_hint": "unsupported_hint_type"}
		resp, err := env.PostJSON("/api/v1/auth/token/revoke", body, nil)
		if err != nil {
			t.Fatalf("revoke failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK per RFC 7009, got %d", resp.StatusCode)
		}
	})

	// Case 7.4: SQL Injection payload in token
	t.Run("7.4_SQLInjectionInToken_HandledSafely", func(t *testing.T) {
		body := map[string]string{"token": "' OR '1'='1"}
		resp, err := env.PostJSON("/api/v1/auth/token/revoke", body, nil)
		if err != nil {
			t.Fatalf("revoke failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
	})

	// Case 7.5: 64KB oversized token payload
	t.Run("7.5_OversizedTokenPayload_HandledSafely", func(t *testing.T) {
		body := map[string]string{"token": strings.Repeat("T", 65536)}
		resp, err := env.PostJSON("/api/v1/auth/token/revoke", body, nil)
		if err != nil {
			t.Fatalf("revoke failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("unexpected status code for oversized token: %d", resp.StatusCode)
		}
	})
}

// ---------------------------------------------------------------------------
// 8. Boundary: Me
// ---------------------------------------------------------------------------
func TestTier2_Me_Boundaries(t *testing.T) {
	env := NewTestEnv(t)

	// Case 8.1: Empty Authorization header
	t.Run("8.1_EmptyAuthHeader_Unauthorized", func(t *testing.T) {
		headers := map[string]string{"Authorization": ""}
		resp, err := env.Get("/api/v1/auth/me", headers)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized for empty header, got %d", resp.StatusCode)
		}
	})

	// Case 8.2: Bearer scheme without token string
	t.Run("8.2_BearerWithoutToken_Unauthorized", func(t *testing.T) {
		headers := map[string]string{"Authorization": "Bearer "}
		resp, err := env.Get("/api/v1/auth/me", headers)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized, got %d", resp.StatusCode)
		}
	})

	// Case 8.3: Bearer with non-JWT string
	t.Run("8.3_NonJWTBearer_Unauthorized", func(t *testing.T) {
		headers := map[string]string{"Authorization": "Bearer this-is-plain-text"}
		resp, err := env.Get("/api/v1/auth/me", headers)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized, got %d", resp.StatusCode)
		}
	})

	// Case 8.4: Expired Bearer access token
	t.Run("8.4_ExpiredAccessToken_Unauthorized", func(t *testing.T) {
		expiredSigner, _ := security.NewJWTManager(security.JWTConfig{
			PrivateKeyPEM: env.PrivateKeyPEM,
			KeyID:         jwttest.KeyID,
			AccessExpiry:  -1 * time.Hour, // expired
		})
		expiredToken, _ := expiredSigner.GenerateAccessToken(security.UserTokenClaims{
			UserID:       201,
			TenantID:     uuid.New(),
			TenantUserID: uuid.New(),
			Role:         "F2",
		})

		headers := map[string]string{"Authorization": "Bearer " + expiredToken}
		resp, err := env.Get("/api/v1/auth/me", headers)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized for expired access token, got %d", resp.StatusCode)
		}
	})

	// Case 8.5: RS256 token signed by an unknown / untrusted private key
	t.Run("8.5_UntrustedKeySignedToken_Unauthorized", func(t *testing.T) {
		// Generate an untrusted RSA key
		untrustedKey, _ := rsa.GenerateKey(rand.Reader, 2048)
		untrustedPEM := string(pem.EncodeToMemory(&pem.Block{
			Type:  "RSA PRIVATE KEY",
			Bytes: x509.MarshalPKCS1PrivateKey(untrustedKey),
		}))
		untrustedSigner, _ := security.NewJWTManager(security.JWTConfig{
			PrivateKeyPEM: untrustedPEM,
			KeyID:         "untrusted-rogue-key",
		})
		rogueToken, _ := untrustedSigner.GenerateAccessToken(security.UserTokenClaims{
			UserID:       201,
			TenantID:     uuid.New(),
			TenantUserID: uuid.New(),
			Role:         "F2",
		})

		headers := map[string]string{"Authorization": "Bearer " + rogueToken}
		resp, err := env.Get("/api/v1/auth/me", headers)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized for untrusted key, got %d", resp.StatusCode)
		}
	})
}

// ---------------------------------------------------------------------------
// 9. Boundary: JWKS
// ---------------------------------------------------------------------------
func TestTier2_JWKS_Boundaries(t *testing.T) {
	env := NewTestEnv(t)

	// Case 9.1: Method Not Allowed on POST
	t.Run("9.1_POSTMethodNotAllowed_HandledCleanly", func(t *testing.T) {
		resp, err := env.PostJSON("/.well-known/jwks.json", "{}", nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusMethodNotAllowed && resp.StatusCode != http.StatusNotFound {
			t.Fatalf("expected 405 Method Not Allowed or 404, got %d", resp.StatusCode)
		}
	})

	// Case 9.2: Query parameters ignored cleanly
	t.Run("9.2_ExtraneousQueryParams_IgnoredCleanly", func(t *testing.T) {
		resp, err := env.Get("/.well-known/jwks.json?version=2&format=raw", nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
	})

	// Case 9.3: Accept text/html header returns valid JSON
	t.Run("9.3_AcceptHTMLHeader_ReturnsValidJSON", func(t *testing.T) {
		headers := map[string]string{"Accept": "text/html,application/xhtml+xml"}
		resp, err := env.Get("/.well-known/jwks.json", headers)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
		contentType := resp.Header.Get("Content-Type")
		if !strings.Contains(contentType, "application/json") {
			t.Fatalf("expected application/json Content-Type, got %s", contentType)
		}
	})

	// Case 9.4: High-concurrency GET requests (30 rapid requests)
	t.Run("9.4_HighConcurrencyGET_AllPass", func(t *testing.T) {
		var wg sync.WaitGroup
		errChan := make(chan error, 30)
		for i := 0; i < 30; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r, err := env.Get("/.well-known/jwks.json", nil)
				if err != nil {
					errChan <- err
					return
				}
				if r.StatusCode != http.StatusOK {
					errChan <- fmt.Errorf("got status %d", r.StatusCode)
				}
			}()
		}
		wg.Wait()
		close(errChan)
		for err := range errChan {
			t.Fatalf("concurrent JWKS request failed: %v", err)
		}
	})

	// Case 9.5: HEAD request
	t.Run("9.5_HEADRequest_HandledCleanly", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodHead, env.BaseURL+"/.well-known/jwks.json", nil)
		resp, err := env.Do(req)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("unexpected status for HEAD: %d", resp.StatusCode)
		}
	})
}

// ---------------------------------------------------------------------------
// 10. Boundary: OpenIDConfiguration
// ---------------------------------------------------------------------------
func TestTier2_OpenIDConfiguration_Boundaries(t *testing.T) {
	env := NewTestEnv(t)

	// Case 10.1: Method Not Allowed on POST
	t.Run("10.1_POSTMethodNotAllowed_HandledCleanly", func(t *testing.T) {
		resp, err := env.PostJSON("/.well-known/openid-configuration", "{}", nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusMethodNotAllowed && resp.StatusCode != http.StatusNotFound {
			t.Fatalf("expected 405 Method Not Allowed or 404, got %d", resp.StatusCode)
		}
	})

	// Case 10.2: Query parameters ignored cleanly
	t.Run("10.2_QueryParams_IgnoredCleanly", func(t *testing.T) {
		resp, err := env.Get("/.well-known/openid-configuration?tenant=all", nil)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
	})

	// Case 10.3: Custom headers handled without error
	t.Run("10.3_CustomHeaders_HandledCleanly", func(t *testing.T) {
		headers := map[string]string{
			"X-Forwarded-For":   "203.0.113.195",
			"X-Custom-Client":   "Zentrix-Mobile-App",
			"User-Agent":        "Mozilla/5.0 (iPhone; CPU iPhone OS 16_5)",
			"X-Request-TraceID": "trace-uuid-12345",
		}
		resp, err := env.Get("/.well-known/openid-configuration", headers)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
	})

	// Case 10.4: High-concurrency GET requests
	t.Run("10.4_HighConcurrencyGET_AllPass", func(t *testing.T) {
		var wg sync.WaitGroup
		errChan := make(chan error, 30)
		for i := 0; i < 30; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r, err := env.Get("/.well-known/openid-configuration", nil)
				if err != nil {
					errChan <- err
					return
				}
				if r.StatusCode != http.StatusOK {
					errChan <- fmt.Errorf("got status %d", r.StatusCode)
				}
			}()
		}
		wg.Wait()
		close(errChan)
		for err := range errChan {
			t.Fatalf("concurrent OpenID config request failed: %v", err)
		}
	})

	// Case 10.5: HEAD request
	t.Run("10.5_HEADRequest_HandledCleanly", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodHead, env.BaseURL+"/.well-known/openid-configuration", nil)
		resp, err := env.Do(req)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("unexpected status for HEAD: %d", resp.StatusCode)
		}
	})
}
