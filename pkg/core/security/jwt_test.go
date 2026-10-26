package security

import (
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const testSecret = "test-secret-key-at-least-32-bytes!!"

func newTestManager() *JWTManager {
	return NewJWTManager(JWTConfig{SecretKey: testSecret, KeyID: "zentrix-key"})
}

func signRaw(t *testing.T, method jwt.SigningMethod, key any, claims jwt.MapClaims) string {
	t.Helper()
	s, err := jwt.NewWithClaims(method, claims).SignedString(key)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return s
}

func TestExtractUserID_AcceptsAccessToken(t *testing.T) {
	m := newTestManager()
	tok, err := m.GenerateAccessToken(42)
	if err != nil {
		t.Fatal(err)
	}
	id, err := m.ExtractUserID("Bearer " + tok)
	if err != nil || id != 42 {
		t.Fatalf("got id=%d err=%v, want 42", id, err)
	}
}

func TestRefreshTokenRejectedAsAccess(t *testing.T) {
	m := newTestManager()
	refresh, _ := m.GenerateRefreshToken(42)

	if _, err := m.ExtractUserID(refresh); !errors.Is(err, ErrWrongTokenType) {
		t.Fatalf("ExtractUserID(refresh) err = %v, want ErrWrongTokenType", err)
	}
	if _, err := m.ExtractCaller(refresh); !errors.Is(err, ErrWrongTokenType) {
		t.Fatalf("ExtractCaller(refresh) err = %v, want ErrWrongTokenType", err)
	}
	if id, err := m.ExtractRefreshUserID(refresh); err != nil || id != 42 {
		t.Fatalf("ExtractRefreshUserID = %d, %v", id, err)
	}

	adminRefresh, _ := m.GenerateAdminRefreshToken("adm-1", "OPERATOR")
	if _, err := m.ExtractCaller(adminRefresh); !errors.Is(err, ErrWrongTokenType) {
		t.Fatalf("ExtractCaller(admin refresh) err = %v, want ErrWrongTokenType", err)
	}
}

func TestExtractCaller(t *testing.T) {
	m := newTestManager()

	user, _ := m.GenerateAccessToken(7)
	c, err := m.ExtractCaller(user)
	if err != nil || c.IsAdmin || c.UserID != 7 {
		t.Fatalf("user caller = %+v, %v", c, err)
	}

	admin, _ := m.GenerateAdminAccessToken("adm-1", "SUPER_ADMIN")
	c, err = m.ExtractCaller(admin)
	if err != nil || !c.IsAdmin || c.AdminID != "adm-1" || c.AdminRole != "SUPER_ADMIN" {
		t.Fatalf("admin caller = %+v, %v", c, err)
	}

	// A user token that merely carries a "role" claim must not become admin.
	forged := signRaw(t, jwt.SigningMethodHS256, []byte(testSecret), jwt.MapClaims{
		"iss": "zentrix-key", "exp": time.Now().Add(time.Hour).Unix(),
		"token_type": TokenTypeAccess, "user_id": 7, "role": "SUPER_ADMIN",
	})
	c, err = m.ExtractCaller(forged)
	if err != nil || c.IsAdmin {
		t.Fatalf("role claim on user token granted admin: %+v, %v", c, err)
	}
}

func TestParseClaims_Rejections(t *testing.T) {
	m := newTestManager()
	valid := func(extra jwt.MapClaims) jwt.MapClaims {
		c := jwt.MapClaims{"iss": "zentrix-key", "exp": time.Now().Add(time.Hour).Unix(), "token_type": TokenTypeAccess, "user_id": 1}
		for k, v := range extra {
			c[k] = v
		}
		return c
	}
	noExp := valid(nil)
	delete(noExp, "exp")

	cases := map[string]string{
		"missing exp":   signRaw(t, jwt.SigningMethodHS256, []byte(testSecret), noExp),
		"expired":       signRaw(t, jwt.SigningMethodHS256, []byte(testSecret), valid(jwt.MapClaims{"exp": time.Now().Add(-time.Minute).Unix()})),
		"wrong issuer":  signRaw(t, jwt.SigningMethodHS256, []byte(testSecret), valid(jwt.MapClaims{"iss": "other"})),
		"wrong secret":  signRaw(t, jwt.SigningMethodHS256, []byte("another-secret"), valid(nil)),
		"wrong alg":     signRaw(t, jwt.SigningMethodHS512, []byte(testSecret), valid(nil)),
		"no token type": signRaw(t, jwt.SigningMethodHS256, []byte(testSecret), valid(jwt.MapClaims{"token_type": ""})),
		"empty":         "Bearer ",
	}
	for name, tok := range cases {
		if _, err := m.ExtractUserID(tok); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestUserIDClaimValidation(t *testing.T) {
	m := newTestManager()
	for _, bad := range []any{-1, 0, 1.5, "7"} {
		tok := signRaw(t, jwt.SigningMethodHS256, []byte(testSecret), jwt.MapClaims{
			"iss": "zentrix-key", "exp": time.Now().Add(time.Hour).Unix(),
			"token_type": TokenTypeAccess, "user_id": bad,
		})
		if _, err := m.ExtractUserID(tok); err == nil {
			t.Errorf("user_id=%v accepted", bad)
		}
	}
}

func TestMissingSecretFailsClosed(t *testing.T) {
	m := NewJWTManager(JWTConfig{})
	if _, err := m.GenerateAccessToken(1); !errors.Is(err, ErrMissingSecretKey) {
		t.Fatalf("sign err = %v", err)
	}
	// A token signed with an empty HMAC key must not validate.
	tok := signRaw(t, jwt.SigningMethodHS256, []byte(""), jwt.MapClaims{
		"exp": time.Now().Add(time.Hour).Unix(), "token_type": TokenTypeAccess, "user_id": 1,
	})
	if _, err := m.ExtractUserID(tok); !errors.Is(err, ErrMissingSecretKey) {
		t.Fatalf("parse err = %v", err)
	}
}
