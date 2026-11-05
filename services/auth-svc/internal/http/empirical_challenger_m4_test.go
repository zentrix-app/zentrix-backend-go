package http

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	coreMiddleware "github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	authMiddleware "github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/middleware"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/service"
)

// ============================================================================
// 1. Error Mapping & Error Wrapping Adversarial Probes
// ============================================================================

func TestEmpiricalChallenge_MapAuthError_WrappingAndUnwrapping(t *testing.T) {
	testCases := []struct {
		name         string
		err          error
		expectedCode int
	}{
		{
			name:         "Double-wrapped ErrWrongPassword -> 401",
			err:          fmt.Errorf("layer2: %w", fmt.Errorf("layer1: %w", service.ErrWrongPassword)),
			expectedCode: http.StatusUnauthorized,
		},
		{
			name:         "Double-wrapped ErrUserNotFound -> 401",
			err:          fmt.Errorf("query user failed: %w", fmt.Errorf("db: %w", service.ErrUserNotFound)),
			expectedCode: http.StatusUnauthorized,
		},
		{
			name:         "Wrapped ErrUnauthorized -> 401",
			err:          fmt.Errorf("token invalid: %w", service.ErrUnauthorized),
			expectedCode: http.StatusUnauthorized,
		},
		{
			name:         "Wrapped ErrSSOFailed -> 401",
			err:          fmt.Errorf("oauth failed: %w", service.ErrSSOFailed),
			expectedCode: http.StatusUnauthorized,
		},
		{
			name:         "Wrapped ErrUserNotActivated -> 403",
			err:          fmt.Errorf("status check: %w", service.ErrUserNotActivated),
			expectedCode: http.StatusForbidden,
		},
		{
			name:         "Wrapped ErrAccountLocked -> 403",
			err:          fmt.Errorf("security policy: %w", service.ErrAccountLocked),
			expectedCode: http.StatusForbidden,
		},
		{
			name:         "Wrapped ErrSSOEmailRequired -> 403",
			err:          fmt.Errorf("claims missing: %w", service.ErrSSOEmailRequired),
			expectedCode: http.StatusForbidden,
		},
		{
			name:         "Wrapped ErrSSOEmailNotVerified -> 403",
			err:          fmt.Errorf("email verification: %w", service.ErrSSOEmailNotVerified),
			expectedCode: http.StatusForbidden,
		},
		{
			name:         "Wrapped ErrSSOConflict -> 409",
			err:          fmt.Errorf("user exists under another tenant: %w", service.ErrSSOConflict),
			expectedCode: http.StatusConflict,
		},
		{
			name:         "Wrapped ErrSSOProviderError -> 502",
			err:          fmt.Errorf("broker responded 503: %w", service.ErrSSOProviderError),
			expectedCode: http.StatusBadGateway,
		},
		{
			name:         "Triple-wrapped ErrDBError -> 500",
			err:          fmt.Errorf("auth: %w", fmt.Errorf("repo: %w", fmt.Errorf("pgx: %w", service.ErrDBError))),
			expectedCode: http.StatusInternalServerError,
		},
		{
			name:         "Triple-wrapped ErrInternal -> 500",
			err:          fmt.Errorf("svc: %w", fmt.Errorf("crypto: %w", fmt.Errorf("entropy: %w", service.ErrInternal))),
			expectedCode: http.StatusInternalServerError,
		},
		{
			name:         "Context Canceled -> default 400",
			err:          fmt.Errorf("request aborted: %w", context.Canceled),
			expectedCode: http.StatusBadRequest,
		},
		{
			name:         "Context Deadline Exceeded -> default 400",
			err:          fmt.Errorf("downstream timed out: %w", context.DeadlineExceeded),
			expectedCode: http.StatusBadRequest,
		},
		{
			name:         "Arbitrary Unknown Application Error -> default 400",
			err:          errors.New("custom business logic violation"),
			expectedCode: http.StatusBadRequest,
		},
		{
			name:         "Multi-error Join containing ErrWrongPassword -> 401",
			err:          errors.Join(errors.New("log event failed"), service.ErrWrongPassword),
			expectedCode: http.StatusUnauthorized,
		},
		{
			name:         "Multi-error Join containing ErrDBError -> 500",
			err:          errors.Join(errors.New("cache miss"), service.ErrDBError),
			expectedCode: http.StatusInternalServerError,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			c, rec := newTestContext(http.MethodGet, "/dummy", nil)
			err := mapAuthError(c, tc.err)
			if err != nil {
				t.Fatalf("mapAuthError returned unexpected error: %v", err)
			}
			if rec.Code != tc.expectedCode {
				t.Fatalf("expected HTTP status %d, got %d (body: %s)", tc.expectedCode, rec.Code, rec.Body.String())
			}
		})
	}
}

// ============================================================================
// 2. JWKS RFC 7517 & Cryptographic Verification Probes
// ============================================================================

func TestEmpiricalChallenge_JWKS_RFC7517_FullCompliance(t *testing.T) {
	log := newTestLogger()

	t.Run("RFC 7517 public key reconstruction and signature verification", func(t *testing.T) {
		// Generate real RSA key pair
		rawKey, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatalf("failed to generate rsa key: %v", err)
		}
		privDER := x509.MarshalPKCS1PrivateKey(rawKey)
		privPEM := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: privDER}))
		pubDER, err := x509.MarshalPKIXPublicKey(&rawKey.PublicKey)
		if err != nil {
			t.Fatalf("marshal public key: %v", err)
		}
		pubPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))

		testKid := "zentrix-auth-key-2026"
		jwtMgr, err := security.NewJWTManager(security.JWTConfig{
			PrivateKeyPEM: privPEM,
			PublicKeyPEM:  pubPEM,
			KeyID:         testKid,
		})
		if err != nil {
			t.Fatalf("failed to create jwt manager: %v", err)
		}

		handler := NewAuthHandler(log, &mockAuthService{}).WithJWTManager(jwtMgr)
		c, rec := newTestContext(http.MethodGet, "/.well-known/jwks.json", nil)
		err = handler.JWKS(c)
		if err != nil {
			t.Fatalf("handler JWKS returned error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", rec.Code)
		}

		// Verify RFC 7517 JWKS structure
		var jwks struct {
			Keys []map[string]string `json:"keys"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &jwks); err != nil {
			t.Fatalf("failed to parse JWKS JSON: %v", err)
		}
		if len(jwks.Keys) != 1 {
			t.Fatalf("expected exactly 1 key, got %d", len(jwks.Keys))
		}

		k := jwks.Keys[0]
		// Mandatory parameters per RFC 7517 / RFC 7518
		if k["kty"] != "RSA" {
			t.Fatalf("expected kty 'RSA', got %q", k["kty"])
		}
		if k["use"] != "sig" {
			t.Fatalf("expected use 'sig', got %q", k["use"])
		}
		if k["alg"] != "RS256" {
			t.Fatalf("expected alg 'RS256', got %q", k["alg"])
		}
		if k["kid"] != testKid {
			t.Fatalf("expected kid %q, got %q", testKid, k["kid"])
		}

		// Decode modulus n (base64url without padding)
		nBytes, err := base64.RawURLEncoding.DecodeString(k["n"])
		if err != nil {
			t.Fatalf("failed to base64url decode modulus n: %v", err)
		}
		// Decode exponent e (base64url without padding)
		eBytes, err := base64.RawURLEncoding.DecodeString(k["e"])
		if err != nil {
			t.Fatalf("failed to base64url decode exponent e: %v", err)
		}

		reconstructedN := new(big.Int).SetBytes(nBytes)
		reconstructedE := int(new(big.Int).SetBytes(eBytes).Int64())

		if reconstructedN.Cmp(rawKey.N) != 0 {
			t.Fatalf("reconstructed modulus N does not match original private key N")
		}
		if reconstructedE != rawKey.E {
			t.Fatalf("reconstructed exponent E %d does not match original %d", reconstructedE, rawKey.E)
		}

		// Empirical signature verification:
		// Sign a test message with rawKey, verify using reconstructed RSA public key
		message := []byte("empirically-proven-rf7517-signature")
		hashed := sha256.Sum256(message)
		signature, err := rsa.SignPKCS1v15(rand.Reader, rawKey, crypto.SHA256, hashed[:])
		if err != nil {
			t.Fatalf("failed to sign message: %v", err)
		}

		reconstructedPubKey := &rsa.PublicKey{
			N: reconstructedN,
			E: reconstructedE,
		}
		err = rsa.VerifyPKCS1v15(reconstructedPubKey, crypto.SHA256, hashed[:], signature)
		if err != nil {
			t.Fatalf("signature verification failed against reconstructed JWK: %v", err)
		}
	})

	t.Run("JWKS handles nil JWTManager and nil PublicKey safely", func(t *testing.T) {
		hNil := NewAuthHandler(log, &mockAuthService{})
		c, rec := newTestContext(http.MethodGet, "/.well-known/jwks.json", nil)
		_ = hNil.JWKS(c)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500 when jwtManager is nil, got %d", rec.Code)
		}

		// Create JWTManager without keys
		jwtMgrEmpty, _ := security.NewJWTManager(security.JWTConfig{})
		hEmpty := NewAuthHandler(log, &mockAuthService{}).WithJWTManager(jwtMgrEmpty)
		c2, rec2 := newTestContext(http.MethodGet, "/.well-known/jwks.json", nil)
		_ = hEmpty.JWKS(c2)
		if rec2.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500 when public key is nil, got %d", rec2.Code)
		}
	})
}

// ============================================================================
// 3. OpenID Configuration RFC 8414 & Edge Header Probes
// ============================================================================

func TestEmpiricalChallenge_OpenIDConfiguration_RFC8414_Compliance(t *testing.T) {
	log := newTestLogger()
	handler := NewAuthHandler(log, &mockAuthService{})

	t.Run("RFC 8414 required discovery fields and endpoint parity", func(t *testing.T) {
		c, rec := newTestContext(http.MethodGet, "/.well-known/openid-configuration", nil)
		c.Request().Host = "identity.zentrix.io:8080"
		c.Request().Header.Set("X-Forwarded-Proto", "https")

		err := handler.OpenIDConfiguration(c)
		if err != nil {
			t.Fatalf("handler returned error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", rec.Code)
		}

		var doc map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatalf("failed to unmarshal JSON: %v", err)
		}

		expectedBase := "https://identity.zentrix.io:8080"
		if doc["issuer"] != expectedBase {
			t.Fatalf("expected issuer %q, got %v", expectedBase, doc["issuer"])
		}
		if doc["authorization_endpoint"] != expectedBase+"/api/v1/auth/sso/authorize" {
			t.Fatalf("mismatched authorization_endpoint: %v", doc["authorization_endpoint"])
		}
		if doc["token_endpoint"] != expectedBase+"/api/v1/auth/sso/callback" {
			t.Fatalf("mismatched token_endpoint: %v", doc["token_endpoint"])
		}
		if doc["jwks_uri"] != expectedBase+"/.well-known/jwks.json" {
			t.Fatalf("mismatched jwks_uri: %v", doc["jwks_uri"])
		}

		// Required arrays
		respTypes, ok := doc["response_types_supported"].([]any)
		if !ok || len(respTypes) == 0 || respTypes[0] != "code" {
			t.Fatalf("invalid response_types_supported: %v", doc["response_types_supported"])
		}

		subjTypes, ok := doc["subject_types_supported"].([]any)
		if !ok || len(subjTypes) == 0 || subjTypes[0] != "public" {
			t.Fatalf("invalid subject_types_supported: %v", doc["subject_types_supported"])
		}

		algs, ok := doc["id_token_signing_alg_values_supported"].([]any)
		if !ok || len(algs) == 0 || algs[0] != "RS256" {
			t.Fatalf("invalid id_token_signing_alg_values_supported: %v", doc["id_token_signing_alg_values_supported"])
		}

		pkceMethods, ok := doc["code_challenge_methods_supported"].([]any)
		if !ok || len(pkceMethods) == 0 || pkceMethods[0] != "S256" {
			t.Fatalf("invalid code_challenge_methods_supported: %v", doc["code_challenge_methods_supported"])
		}

		scopes, ok := doc["scopes_supported"].([]any)
		if !ok || len(scopes) < 3 {
			t.Fatalf("invalid scopes_supported: %v", doc["scopes_supported"])
		}
	})

	t.Run("Scheme resolution with native TLS connection", func(t *testing.T) {
		c, rec := newTestContext(http.MethodGet, "/.well-known/openid-configuration", nil)
		c.Request().TLS = &tls.ConnectionState{} // Simulates TLS connection
		c.Request().Host = "secure.zentrix.internal"

		_ = handler.OpenIDConfiguration(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}

		var doc map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &doc)
		if doc["issuer"] != "https://secure.zentrix.internal" {
			t.Fatalf("expected https scheme for TLS request, got %v", doc["issuer"])
		}
	})
}

// ============================================================================
// 4. AuthMiddleware Adversarial Token Probing on /api/v1/auth/me
// ============================================================================

func TestEmpiricalChallenge_AuthMiddleware_AdversarialTokens(t *testing.T) {
	// Generate distinct genuine and attacker RSA key pairs
	genuineKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate genuine key: %v", err)
	}
	genuinePrivPEM := string(pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(genuineKey),
	}))
	genuinePubDER, _ := x509.MarshalPKIXPublicKey(&genuineKey.PublicKey)
	genuinePubPEM := string(pem.EncodeToMemory(&pem.Block{
		Type:  "PUBLIC KEY",
		Bytes: genuinePubDER,
	}))

	const serverKeyID = security.DefaultKeyID
	genuineSigner, err := security.NewJWTManager(security.JWTConfig{
		PrivateKeyPEM: genuinePrivPEM,
		PublicKeyPEM:  genuinePubPEM,
		KeyID:         serverKeyID,
	})
	if err != nil {
		t.Fatalf("new genuine signer: %v", err)
	}

	genuineVerifier, err := security.NewJWTManager(security.JWTConfig{
		PublicKeyPEM: genuinePubPEM,
		KeyID:        serverKeyID,
	})
	if err != nil {
		t.Fatalf("new genuine verifier: %v", err)
	}

	mockSvc := &mockAuthService{
		getProfileFn: func(ctx context.Context, userID uint) (*dto.GetProfileResponse, error) {
			return &dto.GetProfileResponse{
				ID:    uint64(userID),
				Email: "challenger@zentrix.com",
			}, nil
		},
	}
	log := newTestLogger()
	handler := NewAuthHandler(log, mockSvc).WithJWTManager(genuineSigner)

	e := echo.New()
	SetupRoutes(e, Handlers{AuthHandler: handler}, nil, genuineVerifier)

	t.Run("Attack: Expired JWT token is rejected with 401", func(t *testing.T) {
		expiredClaims := jwt.MapClaims{
			"user_id":        uint(42),
			"tenant_id":      uuid.New().String(),
			"tenant_user_id": uuid.New().String(),
			"token_type":     security.TokenTypeAccess,
			"exp":            time.Now().Add(-1 * time.Hour).Unix(),
			"iat":            time.Now().Add(-2 * time.Hour).Unix(),
			"iss":            serverKeyID,
		}
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, expiredClaims)
		tok.Header["kid"] = serverKeyID
		signedStr, err := tok.SignedString(genuineKey)
		if err != nil {
			t.Fatalf("sign expired token: %v", err)
		}

		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
		req.Header.Set("Authorization", "Bearer "+signedStr)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for expired token, got %d", rec.Code)
		}
	})

	t.Run("Attack: Algorithm confusion with 'none' alg is rejected with 401", func(t *testing.T) {
		header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
		claimsJSON := fmt.Sprintf(`{"user_id":42,"token_type":"access","exp":%d,"iss":%q}`,
			time.Now().Add(time.Hour).Unix(), serverKeyID)
		payload := base64.RawURLEncoding.EncodeToString([]byte(claimsJSON))
		noneToken := header + "." + payload + "."

		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
		req.Header.Set("Authorization", "Bearer "+noneToken)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for 'none' algorithm token, got %d", rec.Code)
		}
	})

	t.Run("Attack: Algorithm confusion with HS256 (HMAC with RSA public key) is rejected with 401", func(t *testing.T) {
		hsClaims := jwt.MapClaims{
			"user_id":    uint(42),
			"token_type": security.TokenTypeAccess,
			"exp":        time.Now().Add(time.Hour).Unix(),
			"iss":        serverKeyID,
		}
		hsTok := jwt.NewWithClaims(jwt.SigningMethodHS256, hsClaims)
		hsSigned, err := hsTok.SignedString([]byte("some-public-key-bytes"))
		if err != nil {
			t.Fatalf("failed to sign hs256: %v", err)
		}

		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
		req.Header.Set("Authorization", "Bearer "+hsSigned)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for HS256 token, got %d", rec.Code)
		}
	})

	t.Run("Attack: Untrusted/Forged RSA key pair is rejected with 401", func(t *testing.T) {
		forgedKey, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatalf("generate forged rsa key: %v", err)
		}
		forgedClaims := jwt.MapClaims{
			"user_id":    uint(999),
			"token_type": security.TokenTypeAccess,
			"exp":        time.Now().Add(time.Hour).Unix(),
			"iss":        serverKeyID,
		}
		forgedTok := jwt.NewWithClaims(jwt.SigningMethodRS256, forgedClaims)
		forgedTok.Header["kid"] = serverKeyID
		forgedSigned, err := forgedTok.SignedString(forgedKey)
		if err != nil {
			t.Fatalf("sign forged token: %v", err)
		}

		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
		req.Header.Set("Authorization", "Bearer "+forgedSigned)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for forged RSA signature, got %d", rec.Code)
		}
	})

	t.Run("Attack: Wrong token_type (Refresh token sent to /me) is rejected with 401", func(t *testing.T) {
		refreshToken, err := genuineSigner.GenerateRefreshToken(security.UserTokenClaims{
			UserID:       55,
			TenantID:     uuid.New(),
			TenantUserID: uuid.New(),
			Role:         "TRADER",
		})
		if err != nil {
			t.Fatalf("generate refresh token: %v", err)
		}

		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
		req.Header.Set("Authorization", "Bearer "+refreshToken)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 when refresh token is presented as access token, got %d", rec.Code)
		}
	})

	t.Run("Attack: Wrong token_type (Admin Access token sent to /me) is rejected with 401", func(t *testing.T) {
		adminAccessToken, err := genuineSigner.GenerateAdminAccessToken(uuid.New().String(), "SUPER_ADMIN")
		if err != nil {
			t.Fatalf("generate admin access token: %v", err)
		}

		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
		req.Header.Set("Authorization", "Bearer "+adminAccessToken)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 when admin access token is presented as user access token, got %d", rec.Code)
		}
	})

	t.Run("Attack: Corrupted / Garbage token structures are rejected with 401", func(t *testing.T) {
		validToken, err := genuineSigner.GenerateAccessToken(security.UserTokenClaims{
			UserID:       1,
			TenantID:     uuid.New(),
			TenantUserID: uuid.New(),
			Role:         "TRADER",
		})
		if err != nil {
			t.Fatalf("generate valid token: %v", err)
		}

		garbageCases := []struct {
			name   string
			header string
		}{
			{"Bare Bearer prefix", "Bearer "},
			{"Bearer with trailing spaces", "Bearer    "},
			{"Single segment token", "Bearer notatoken"},
			{"Two segment token", "Bearer part1.part2"},
			{"Four segment token", "Bearer a.b.c.d"},
			{"Non-base64 characters", "Bearer @@!!$$.&&%%.##"},
			{"Truncated signature", "Bearer " + validToken[:len(validToken)-12]},
			{"Basic auth header", "Basic dXNlcjpwYXNz"},
		}

		for _, gc := range garbageCases {
			t.Run(gc.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
				req.Header.Set("Authorization", gc.header)
				rec := httptest.NewRecorder()
				e.ServeHTTP(rec, req)

				if rec.Code != http.StatusUnauthorized {
					t.Fatalf("expected 401 for %s, got %d", gc.name, rec.Code)
				}
			})
		}
	})

	t.Run("Edge case: nil JWTManager in AuthMiddleware returns 401 gracefully", func(t *testing.T) {
		mid := authMiddleware.AuthMiddleware(nil)
		h := mid(func(c echo.Context) error {
			return c.String(http.StatusOK, "should-not-reach")
		})

		dummyE := echo.New()
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.Header.Set("Authorization", "Bearer some-token")
		rec := httptest.NewRecorder()
		c := dummyE.NewContext(req, rec)

		err := h(c)
		if err != nil {
			t.Fatalf("unexpected handler error: %v", err)
		}
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 when jwtManager is nil, got %d", rec.Code)
		}
	})
}

// ============================================================================
// 5. Payload Fuzzing, Boundary Conditions & Context Stress
// ============================================================================

func TestEmpiricalChallenge_PayloadFuzzingAndEdgeCases(t *testing.T) {
	log := newTestLogger()
	mockSvc := &mockAuthService{}
	h := NewAuthHandler(log, mockSvc)

	t.Run("Nil body handling on Login", func(t *testing.T) {
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/login", nil)
		_ = h.Login(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for nil body on Login, got %d", rec.Code)
		}
	})

	t.Run("Empty JSON object on Login", func(t *testing.T) {
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/login", strings.NewReader("{}"))
		_ = h.Login(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for empty object on Login, got %d", rec.Code)
		}
	})

	t.Run("JSON array on Login", func(t *testing.T) {
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/login", strings.NewReader("[]"))
		_ = h.Login(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for JSON array on Login, got %d", rec.Code)
		}
	})

	t.Run("JSON primitive number on Login", func(t *testing.T) {
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/login", strings.NewReader("12345"))
		_ = h.Login(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for primitive number on Login, got %d", rec.Code)
		}
	})

	t.Run("Large 256KB payload on Login does not cause crash", func(t *testing.T) {
		largeEmail := strings.Repeat("a", 256*1024) + "@zentrix.com"
		body := fmt.Sprintf(`{"email":%q,"password":"secret"}`, largeEmail)
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/login", strings.NewReader(body))

		mockSvc.loginFn = func(ctx context.Context, req *dto.LoginRequest) (*dto.LoginResponse, error) {
			return &dto.LoginResponse{AccessToken: "token"}, nil
		}
		_ = h.Login(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	})

	t.Run("SSOAuthorize with nil body", func(t *testing.T) {
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/sso/authorize", nil)
		_ = h.SSOAuthorize(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("SSOLogin with nil body", func(t *testing.T) {
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/sso/callback", nil)
		_ = h.SSOLogin(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("RefreshToken with nil body", func(t *testing.T) {
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/token/refresh", nil)
		_ = h.RefreshToken(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("RevokeToken with nil body", func(t *testing.T) {
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/token/revoke", nil)
		_ = h.RevokeToken(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})

	t.Run("RevokeToken with whitespace only token", func(t *testing.T) {
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/token/revoke", strings.NewReader(`{"token":"   "}`))
		_ = h.RevokeToken(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for whitespace token, got %d", rec.Code)
		}
	})

	t.Run("Logout handles malformed JSON without failure (idempotent)", func(t *testing.T) {
		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/logout", strings.NewReader("{corrupted-json"))
		_ = h.Logout(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for idempotent logout, got %d", rec.Code)
		}
	})

	t.Run("GetProfile with invalid context types", func(t *testing.T) {
		// LocalsUserID set to wrong type (string instead of uint)
		c, rec := newTestContext(http.MethodGet, "/api/v1/auth/me", nil)
		c.Set(coreMiddleware.LocalsUserID, "not-a-uint")
		_ = h.GetProfile(c)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 when LocalsUserID is not uint, got %d", rec.Code)
		}

		// 'userID' string key set to wrong type (int instead of uint)
		c2, rec2 := newTestContext(http.MethodGet, "/api/v1/auth/me", nil)
		c2.Set("userID", int(123))
		_ = h.GetProfile(c2)
		if rec2.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 when userID is int not uint, got %d", rec2.Code)
		}
	})

	t.Run("Handler execution with pre-canceled context", func(t *testing.T) {
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()

		mockSvc.loginFn = func(ctx context.Context, req *dto.LoginRequest) (*dto.LoginResponse, error) {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return &dto.LoginResponse{}, nil
		}

		c, rec := newTestContext(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"email":"trader@zentrix.com","password":"secret"}`))
		c.SetRequest(c.Request().WithContext(canceledCtx))

		_ = h.Login(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 when service returns context.Canceled via mapAuthError, got %d", rec.Code)
		}
	})
}
