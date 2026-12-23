package security

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

var (
	keyOnce     sync.Once
	testKey     *rsa.PrivateKey
	otherKey    *rsa.PrivateKey
	testPrivPEM string
	testPubPEM  string
)

func keys(t *testing.T) {
	t.Helper()
	keyOnce.Do(func() {
		testKey, _ = rsa.GenerateKey(rand.Reader, 2048)
		otherKey, _ = rsa.GenerateKey(rand.Reader, 2048)
		testPrivPEM = string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(testKey)}))
		pubDER, _ := x509.MarshalPKIXPublicKey(&testKey.PublicKey)
		testPubPEM = string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))
	})
}

func newTestManager(t *testing.T) *JWTManager {
	t.Helper()
	keys(t)
	m, err := NewJWTManager(JWTConfig{PrivateKeyPEM: testPrivPEM, KeyID: "zentrix-key"})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func newVerifier(t *testing.T) *JWTManager {
	t.Helper()
	keys(t)
	m, err := NewJWTManager(JWTConfig{PublicKeyPEM: testPubPEM, KeyID: "zentrix-key"})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

var testUser = UserTokenClaims{
	UserID:       42,
	TenantID:     uuid.MustParse("00000000-0000-0000-0000-00000000e001"),
	TenantUserID: uuid.MustParse("00000000-0000-0000-0000-0000000000a1"),
	Role:         "F2",
}

func signRaw(t *testing.T, method jwt.SigningMethod, key any, claims jwt.MapClaims) string {
	t.Helper()
	s, err := jwt.NewWithClaims(method, claims).SignedString(key)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return s
}

func validUserClaims(extra jwt.MapClaims) jwt.MapClaims {
	c := jwt.MapClaims{
		"iss": "zentrix-key", "exp": time.Now().Add(time.Hour).Unix(), "token_type": TokenTypeAccess,
		"user_id": 1, "tenant_id": testUser.TenantID.String(), "tenant_user_id": testUser.TenantUserID.String(),
	}
	for k, v := range extra {
		c[k] = v
	}
	return c
}

func TestAccessTokenCarriesTenantClaims(t *testing.T) {
	signer := newTestManager(t)
	tok, err := signer.GenerateAccessToken(testUser)
	if err != nil {
		t.Fatal(err)
	}

	// A verify-only manager (public key) accepts tokens from the signer.
	c, err := newVerifier(t).ExtractCaller("Bearer " + tok)
	if err != nil {
		t.Fatal(err)
	}
	if c.IsAdmin || c.UserID != 42 || c.TenantID != testUser.TenantID || c.TenantUserID != testUser.TenantUserID || c.TenantRole != "F2" {
		t.Fatalf("caller = %+v", c)
	}

	parsed, _ := jwt.NewParser().Parse(tok, func(*jwt.Token) (any, error) { return &testKey.PublicKey, nil })
	if parsed.Header["alg"] != "RS256" || parsed.Header["kid"] != "zentrix-key" {
		t.Fatalf("header = %v", parsed.Header)
	}
}

func TestVerifierCannotSign(t *testing.T) {
	if _, err := newVerifier(t).GenerateAccessToken(testUser); !errors.Is(err, ErrCannotSign) {
		t.Fatalf("err = %v", err)
	}
}

func TestUserTokenRequiresTenantClaims(t *testing.T) {
	m := newTestManager(t)
	if _, err := m.GenerateAccessToken(UserTokenClaims{UserID: 1}); err == nil {
		t.Fatal("token without tenant claims must not be issued")
	}
	for _, missing := range []string{"tenant_id", "tenant_user_id"} {
		claims := validUserClaims(nil)
		delete(claims, missing)
		if _, err := m.ExtractCaller(signRaw(t, jwt.SigningMethodRS256, testKey, claims)); err == nil {
			t.Errorf("token without %s accepted", missing)
		}
	}
	bad := signRaw(t, jwt.SigningMethodRS256, testKey, validUserClaims(jwt.MapClaims{"tenant_id": "not-a-uuid"}))
	if _, err := m.ExtractCaller(bad); err == nil {
		t.Error("invalid tenant_id accepted")
	}
}

func TestRefreshTokenRejectedAsAccess(t *testing.T) {
	m := newTestManager(t)
	refresh, _ := m.GenerateRefreshToken(testUser)

	if _, err := m.ExtractUserID(refresh); !errors.Is(err, ErrWrongTokenType) {
		t.Fatalf("ExtractUserID(refresh) err = %v, want ErrWrongTokenType", err)
	}
	if _, err := m.ExtractCaller(refresh); !errors.Is(err, ErrWrongTokenType) {
		t.Fatalf("ExtractCaller(refresh) err = %v, want ErrWrongTokenType", err)
	}
	if u, err := m.ExtractRefreshUser(refresh); err != nil || u.UserID != 42 || u.TenantUserID != testUser.TenantUserID {
		t.Fatalf("ExtractRefreshUser = %+v, %v", u, err)
	}

	adminRefresh, _ := m.GenerateAdminRefreshToken("adm-1", "OPERATOR")
	if _, err := m.ExtractCaller(adminRefresh); !errors.Is(err, ErrWrongTokenType) {
		t.Fatalf("ExtractCaller(admin refresh) err = %v, want ErrWrongTokenType", err)
	}
}

func TestExtractCallerAdmin(t *testing.T) {
	m := newTestManager(t)

	admin, _ := m.GenerateAdminAccessToken("adm-1", "SUPER_ADMIN")
	c, err := m.ExtractCaller(admin)
	if err != nil || !c.IsAdmin || c.AdminID != "adm-1" || c.AdminRole != "SUPER_ADMIN" {
		t.Fatalf("admin caller = %+v, %v", c, err)
	}

	// A user token that merely carries a "role" claim must not become admin.
	forged := signRaw(t, jwt.SigningMethodRS256, testKey, validUserClaims(jwt.MapClaims{"role": "SUPER_ADMIN"}))
	c, err = m.ExtractCaller(forged)
	if err != nil || c.IsAdmin {
		t.Fatalf("role claim on user token granted admin: %+v, %v", c, err)
	}
}

func TestParseClaims_Rejections(t *testing.T) {
	m := newVerifier(t)
	noExp := validUserClaims(nil)
	delete(noExp, "exp")

	cases := map[string]string{
		"missing exp":   signRaw(t, jwt.SigningMethodRS256, testKey, noExp),
		"expired":       signRaw(t, jwt.SigningMethodRS256, testKey, validUserClaims(jwt.MapClaims{"exp": time.Now().Add(-time.Minute).Unix()})),
		"wrong issuer":  signRaw(t, jwt.SigningMethodRS256, testKey, validUserClaims(jwt.MapClaims{"iss": "other"})),
		"wrong key":     signRaw(t, jwt.SigningMethodRS256, otherKey, validUserClaims(nil)),
		"other rsa alg": signRaw(t, jwt.SigningMethodRS512, testKey, validUserClaims(nil)),
		// Algorithm confusion: HS256 "signed" with the public key PEM as the HMAC secret.
		"hs256 with public key": signRaw(t, jwt.SigningMethodHS256, []byte(testPubPEM), validUserClaims(nil)),
		"no token type":         signRaw(t, jwt.SigningMethodRS256, testKey, validUserClaims(jwt.MapClaims{"token_type": ""})),
		"empty":                 "Bearer ",
	}
	for name, tok := range cases {
		if _, err := m.ExtractUserID(tok); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestUserIDClaimValidation(t *testing.T) {
	m := newVerifier(t)
	for _, bad := range []any{-1, 0, 1.5, "7"} {
		tok := signRaw(t, jwt.SigningMethodRS256, testKey, validUserClaims(jwt.MapClaims{"user_id": bad}))
		if _, err := m.ExtractUserID(tok); err == nil {
			t.Errorf("user_id=%v accepted", bad)
		}
	}
}

func TestNewJWTManagerKeyValidation(t *testing.T) {
	keys(t)
	if _, err := NewJWTManager(JWTConfig{}); !errors.Is(err, ErrMissingKey) {
		t.Fatalf("no key: err = %v", err)
	}
	if _, err := NewJWTManager(JWTConfig{PublicKeyPEM: "not a pem"}); err == nil {
		t.Fatal("garbage public key accepted")
	}
	otherPubDER, _ := x509.MarshalPKIXPublicKey(&otherKey.PublicKey)
	otherPub := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: otherPubDER}))
	if _, err := NewJWTManager(JWTConfig{PrivateKeyPEM: testPrivPEM, PublicKeyPEM: otherPub}); err == nil {
		t.Fatal("mismatched key pair accepted")
	}
	small, _ := rsa.GenerateKey(rand.Reader, 1024)
	smallPEM := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(small)}))
	if _, err := NewJWTManager(JWTConfig{PrivateKeyPEM: smallPEM}); err == nil {
		t.Fatal("1024-bit key accepted")
	}
	// openssl genpkey (make jwt-keys) writes PKCS#8.
	pkcs8, _ := x509.MarshalPKCS8PrivateKey(testKey)
	pkcs8PEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
	if _, err := NewJWTManager(JWTConfig{PrivateKeyPEM: pkcs8PEM, PublicKeyPEM: testPubPEM}); err != nil {
		t.Fatalf("PKCS#8 private key rejected: %v", err)
	}
	var nilManager *JWTManager
	if _, err := nilManager.ExtractCaller("x"); !errors.Is(err, ErrMissingKey) {
		t.Fatalf("nil manager: err = %v", err)
	}
}

func TestLoadPEM(t *testing.T) {
	keys(t)
	path := filepath.Join(t.TempDir(), "pub.pem")
	if err := os.WriteFile(path, []byte(testPubPEM), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadPEM("", path); err != nil || got != testPubPEM {
		t.Fatalf("file: %v", err)
	}
	escaped := "-----BEGIN PUBLIC KEY-----\\nabc\\n-----END PUBLIC KEY-----"
	if got, _ := LoadPEM(escaped, path); got != "-----BEGIN PUBLIC KEY-----\nabc\n-----END PUBLIC KEY-----" {
		t.Fatalf("env value must win and unescape newlines, got %q", got)
	}
	if got, err := LoadPEM("", ""); err != nil || got != "" {
		t.Fatal("no source must return empty")
	}
	if _, err := LoadPEM("", filepath.Join(t.TempDir(), "missing.pem")); err == nil {
		t.Fatal("missing file must fail")
	}
}

func TestParseRefreshToken(t *testing.T) {
	m := newTestManager(t)
	refresh, _ := m.GenerateRefreshToken(testUser)

	rc, err := m.ParseRefreshToken(refresh)
	if err != nil || rc.TokenType != TokenTypeRefresh || rc.ID == "" || rc.User == nil || rc.User.UserID != 42 {
		t.Fatalf("ParseRefreshToken(user) = %+v, %v", rc, err)
	}
	if time.Until(rc.ExpiresAt) <= 0 {
		t.Fatalf("expiry not in the future: %v", rc.ExpiresAt)
	}

	adminRefresh, _ := m.GenerateAdminRefreshToken("adm-1", "OPERATOR")
	ac, err := m.ParseRefreshToken(adminRefresh)
	if err != nil || ac.TokenType != TokenTypeAdminRefresh || ac.AdminID != "adm-1" || ac.AdminRole != "OPERATOR" || ac.ID == rc.ID {
		t.Fatalf("ParseRefreshToken(admin) = %+v, %v", ac, err)
	}

	// Variants that ParseClaims would normalize must not parse as refresh tokens.
	for _, variant := range []string{"Bearer " + refresh, "Bearer  " + refresh, " " + refresh, refresh + "\n"} {
		if _, err := m.ParseRefreshToken(variant); err == nil {
			t.Errorf("variant %q accepted", variant[:10])
		}
	}

	access, _ := m.GenerateAccessToken(testUser)
	if _, err := m.ParseRefreshToken(access); !errors.Is(err, ErrWrongTokenType) {
		t.Fatalf("access token err = %v, want ErrWrongTokenType", err)
	}

	noJTI := signRaw(t, jwt.SigningMethodRS256, testKey, validUserClaims(jwt.MapClaims{"token_type": TokenTypeRefresh}))
	if _, err := m.ParseRefreshToken(noJTI); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("token without jti err = %v, want ErrInvalidToken", err)
	}
}

func TestIssuedAtIsExposed(t *testing.T) {
	m := newTestManager(t)
	id := uuid.NewString()
	before := time.Now().Truncate(time.Second)
	access, _ := m.GenerateAdminAccessToken(id, "OPERATOR")
	refresh, _ := m.GenerateAdminRefreshToken(id, "OPERATOR")
	caller, err := m.ExtractCaller(access)
	if err != nil || caller.IssuedAt.Before(before) || caller.IssuedAt.After(time.Now()) {
		t.Fatalf("access: %+v, %v", caller, err)
	}
	rc, err := m.ParseRefreshToken(refresh)
	if err != nil || rc.IssuedAt.Before(before) || rc.IssuedAt.After(time.Now()) {
		t.Fatalf("refresh: %+v, %v", rc, err)
	}

	noIAT := signRaw(t, jwt.SigningMethodRS256, testKey, jwt.MapClaims{
		"admin_id": id, "token_type": TokenTypeAdminAccess, "iss": "zentrix-key", "exp": time.Now().Add(time.Minute).Unix(),
	})
	if caller, err := m.ExtractCaller(noIAT); err != nil || !caller.IssuedAt.IsZero() {
		t.Fatalf("no iat: %+v, %v", caller, err)
	}
}
