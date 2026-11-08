package brokerv1

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Webhook signature (shared secret per broker):
//
//	X-Zentrix-Timestamp: <unix seconds>
//	X-Zentrix-Signature: sha256=<hex(HMAC-SHA256(secret, timestamp + "." + raw body))>
//
// Signing the timestamp bounds replays to WebhookTolerance; lines are also
// idempotent, so a replay inside the window changes nothing.
const (
	HeaderTimestamp  = "X-Zentrix-Timestamp"
	HeaderSignature  = "X-Zentrix-Signature"
	WebhookTolerance = 5 * time.Minute
)

var (
	ErrBadTimestamp = errors.New("missing or invalid " + HeaderTimestamp)
	ErrStale        = errors.New("webhook timestamp outside tolerance")
	ErrBadSignature = errors.New("invalid webhook signature")
)

// Sign returns the X-Zentrix-Signature value for body sent at timestamp.
func Sign(secret []byte, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// SignNow returns both header values for sending body now.
func SignNow(secret, body []byte, now time.Time) (timestamp, signature string) {
	timestamp = strconv.FormatInt(now.Unix(), 10)
	return timestamp, Sign(secret, timestamp, body)
}

// Verify checks the timestamp window and the signature in constant time.
func Verify(secret []byte, timestamp, signature string, body []byte, now time.Time) error {
	sec, err := strconv.ParseInt(strings.TrimSpace(timestamp), 10, 64)
	if err != nil {
		return ErrBadTimestamp
	}
	if skew := now.Sub(time.Unix(sec, 0)); skew > WebhookTolerance || skew < -WebhookTolerance {
		return ErrStale
	}
	expected := Sign(secret, strings.TrimSpace(timestamp), body)
	sig := normalizeSignature(signature)
	if !hmac.Equal([]byte(expected), []byte(sig)) {
		return ErrBadSignature
	}
	return nil
}

func normalizeSignature(signature string) string {
	sig := strings.ToLower(strings.TrimSpace(signature))
	if !strings.HasPrefix(sig, "sha256=") {
		return "sha256=" + sig
	}
	return sig
}
