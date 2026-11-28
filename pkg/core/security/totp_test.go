package security

import (
	"strings"
	"testing"
	"time"
)

// RFC 6238 Appendix B SHA1 vectors, truncated to 6 digits.
var rfcKey = []byte("12345678901234567890")

func TestTOTPCode_RFC6238Vectors(t *testing.T) {
	cases := []struct {
		unix int64
		want string
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1111111111, "050471"},
		{1234567890, "005924"},
		{2000000000, "279037"},
	}
	for _, tc := range cases {
		if got := TOTPCode(rfcKey, TOTPStep(time.Unix(tc.unix, 0))); got != tc.want {
			t.Errorf("TOTPCode(t=%d) = %s, want %s", tc.unix, got, tc.want)
		}
	}
}

func TestVerifyTOTP_Window(t *testing.T) {
	now := time.Unix(1234567890, 0)
	step := TOTPStep(now)

	for _, d := range []int64{-1, 0, 1} {
		got, ok := VerifyTOTP(rfcKey, TOTPCode(rfcKey, step+d), now)
		if !ok || got != step+d {
			t.Errorf("offset %d: ok=%v step=%d", d, ok, got)
		}
	}
	for _, d := range []int64{-2, 2} {
		if _, ok := VerifyTOTP(rfcKey, TOTPCode(rfcKey, step+d), now); ok {
			t.Errorf("offset %d must be outside the window", d)
		}
	}
	for _, code := range []string{"", "12345", "1234567", "abcdef"} {
		if _, ok := VerifyTOTP(rfcKey, code, now); ok {
			t.Errorf("code %q must be rejected", code)
		}
	}
	if _, ok := VerifyTOTP(nil, TOTPCode(rfcKey, step), now); ok {
		t.Error("empty key must be rejected")
	}
}

func TestTOTPSecretRoundTrip(t *testing.T) {
	secret, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	key, err := DecodeTOTPSecret(strings.ToLower(secret) + "====")
	if err != nil || len(key) != TOTPSecretSize {
		t.Fatalf("decode = %d bytes, %v", len(key), err)
	}
	if _, err := DecodeTOTPSecret("not base32!"); err == nil {
		t.Fatal("expected invalid secret error")
	}
	uri := TOTPProvisioningURI("Zentrix", "admin@x.io", secret)
	if !strings.HasPrefix(uri, "otpauth://totp/Zentrix:admin@x.io?") || !strings.Contains(uri, "secret="+secret) {
		t.Fatalf("unexpected uri %s", uri)
	}
}
