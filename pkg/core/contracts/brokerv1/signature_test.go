package brokerv1

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSignAndVerify(t *testing.T) {
	secret := []byte("top-secret-broker-key-32-bytes-long")
	body := []byte(`{"events":[{"event_id":"evt-1"}]}`)
	now := time.Now().UTC()

	timestamp, sig := SignNow(secret, body, now)
	if err := Verify(secret, timestamp, sig, body, now); err != nil {
		t.Fatalf("expected valid signature, got: %v", err)
	}
}

func TestVerifyTamperedBody(t *testing.T) {
	secret := []byte("top-secret-broker-key-32-bytes-long")
	body := []byte(`{"events":[{"event_id":"evt-1"}]}`)
	now := time.Now().UTC()

	timestamp, sig := SignNow(secret, body, now)
	tampered := []byte(`{"events":[{"event_id":"evt-2"}]}`)
	if err := Verify(secret, timestamp, sig, tampered, now); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("expected ErrBadSignature for tampered body, got: %v", err)
	}
}

func TestVerifyBadSecret(t *testing.T) {
	secret1 := []byte("secret-one-1234567890123456789012")
	secret2 := []byte("secret-two-1234567890123456789012")
	body := []byte(`{"events":[]}`)
	now := time.Now().UTC()

	timestamp, sig := SignNow(secret1, body, now)
	if err := Verify(secret2, timestamp, sig, body, now); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("expected ErrBadSignature for wrong secret, got: %v", err)
	}
}

func TestVerifyTimestampValidity(t *testing.T) {
	secret := []byte("secret-12345678901234567890123456")
	body := []byte(`{}`)
	now := time.Now().UTC()

	t.Run("invalid timestamp string", func(t *testing.T) {
		if err := Verify(secret, "not-a-number", "sig", body, now); !errors.Is(err, ErrBadTimestamp) {
			t.Fatalf("expected ErrBadTimestamp, got: %v", err)
		}
	})

	t.Run("empty timestamp", func(t *testing.T) {
		if err := Verify(secret, "  ", "sig", body, now); !errors.Is(err, ErrBadTimestamp) {
			t.Fatalf("expected ErrBadTimestamp, got: %v", err)
		}
	})

	t.Run("stale past timestamp (>5 min)", func(t *testing.T) {
		past := now.Add(-6 * time.Minute)
		ts, sig := SignNow(secret, body, past)
		if err := Verify(secret, ts, sig, body, now); !errors.Is(err, ErrStale) {
			t.Fatalf("expected ErrStale for old timestamp, got: %v", err)
		}
	})

	t.Run("future timestamp outside tolerance (>5 min)", func(t *testing.T) {
		future := now.Add(6 * time.Minute)
		ts, sig := SignNow(secret, body, future)
		if err := Verify(secret, ts, sig, body, now); !errors.Is(err, ErrStale) {
			t.Fatalf("expected ErrStale for future timestamp, got: %v", err)
		}
	})

	t.Run("timestamp inside tolerance (4 min)", func(t *testing.T) {
		past := now.Add(-4 * time.Minute)
		ts, sig := SignNow(secret, body, past)
		if err := Verify(secret, ts, sig, body, now); err != nil {
			t.Fatalf("expected timestamp within 5min to pass, got: %v", err)
		}
	})
}

func TestVerifyCaseAndPrefixNormalization(t *testing.T) {
	secret := []byte("secret-12345678901234567890123456")
	body := []byte(`{"data":"test"}`)
	now := time.Now().UTC()

	ts, sig := SignNow(secret, body, now) // returns "sha256=<hex>"

	t.Run("uppercase hex digest", func(t *testing.T) {
		upperSig := strings.ToUpper(sig) // "SHA256=<HEX>"
		if err := Verify(secret, ts, upperSig, body, now); err != nil {
			t.Fatalf("expected uppercase signature to be accepted, got: %v", err)
		}
	})

	t.Run("missing sha256 prefix", func(t *testing.T) {
		rawHex := strings.TrimPrefix(sig, "sha256=")
		if err := Verify(secret, ts, rawHex, body, now); err != nil {
			t.Fatalf("expected signature without sha256= prefix to be accepted, got: %v", err)
		}
	})

	t.Run("extra whitespace in header", func(t *testing.T) {
		paddedSig := "  " + sig + " \n"
		paddedTs := " " + ts + " "
		if err := Verify(secret, paddedTs, paddedSig, body, now); err != nil {
			t.Fatalf("expected padded headers to be accepted, got: %v", err)
		}
	})

	t.Run("completely bad signature", func(t *testing.T) {
		if err := Verify(secret, ts, "sha256=deadbeef", body, now); !errors.Is(err, ErrBadSignature) {
			t.Fatalf("expected ErrBadSignature, got: %v", err)
		}
	})
}
