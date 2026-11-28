package security

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// RFC 6238 parameters used by Google Authenticator compatible apps.
const (
	TOTPDigits     = 6
	TOTPPeriod     = 30 * time.Second
	TOTPSkewSteps  = 1
	TOTPSecretSize = 20
)

var (
	ErrInvalidTOTPSecret = errors.New("invalid TOTP secret")
	totpEncoding         = base32.StdEncoding.WithPadding(base32.NoPadding)
)

// GenerateTOTPSecret returns a random base32 (unpadded) TOTP secret.
func GenerateTOTPSecret() (string, error) {
	raw := make([]byte, TOTPSecretSize)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return totpEncoding.EncodeToString(raw), nil
}

// DecodeTOTPSecret decodes a base32 secret, ignoring case, spaces and padding.
func DecodeTOTPSecret(secret string) ([]byte, error) {
	cleaned := strings.ToUpper(strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(secret), " ", ""), "="))
	key, err := totpEncoding.DecodeString(cleaned)
	if err != nil || len(key) == 0 {
		return nil, ErrInvalidTOTPSecret
	}
	return key, nil
}

// TOTPStep returns the RFC 6238 time step that contains t.
func TOTPStep(t time.Time) int64 {
	return t.Unix() / int64(TOTPPeriod/time.Second)
}

// TOTPCode computes the HMAC-SHA1 code for one time step.
func TOTPCode(key []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	bin := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff
	mod := uint32(1)
	for i := 0; i < TOTPDigits; i++ {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", TOTPDigits, bin%mod)
}

// VerifyTOTP returns the matched step; callers must reject an already-used step to stop replay.
func VerifyTOTP(key []byte, code string, now time.Time) (int64, bool) {
	code = strings.TrimSpace(code)
	if len(key) == 0 || len(code) != TOTPDigits {
		return 0, false
	}
	current := TOTPStep(now)
	matched, ok := int64(0), false
	for d := -TOTPSkewSteps; d <= TOTPSkewSteps; d++ {
		step := current + int64(d)
		// Check every step so timing does not reveal which one matched.
		if subtle.ConstantTimeCompare([]byte(TOTPCode(key, step)), []byte(code)) == 1 && !ok {
			matched, ok = step, true
		}
	}
	return matched, ok
}

// TOTPProvisioningURI builds the otpauth:// URI that authenticator apps scan.
func TOTPProvisioningURI(issuer, account, secret string) string {
	q := url.Values{}
	q.Set("secret", secret)
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", fmt.Sprint(TOTPDigits))
	q.Set("period", fmt.Sprint(int(TOTPPeriod/time.Second)))
	label := url.PathEscape(issuer + ":" + account)
	return "otpauth://totp/" + label + "?" + q.Encode()
}
