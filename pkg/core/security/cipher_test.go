package security

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
)

func newTestCipher(t *testing.T) *Cipher {
	t.Helper()
	c, err := NewCipher(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	return c
}

func TestCipherRoundTrip(t *testing.T) {
	c := newTestCipher(t)
	enc, err := c.Encrypt([]byte("client-secret"))
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if !strings.HasPrefix(enc, "v1:") {
		t.Fatalf("missing version prefix: %s", enc)
	}
	got, err := c.Decrypt(enc)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if string(got) != "client-secret" {
		t.Fatalf("got %q", got)
	}
}

func TestCipherRejectsTamperingAndWrongKey(t *testing.T) {
	c := newTestCipher(t)
	enc, _ := c.Encrypt([]byte("client-secret"))

	tampered := enc[:len(enc)-2] + "AA"
	if _, err := c.Decrypt(tampered); err == nil {
		t.Fatal("tampered ciphertext must fail")
	}
	if _, err := c.Decrypt(strings.TrimPrefix(enc, "v1:")); err == nil {
		t.Fatal("missing version prefix must fail")
	}

	other, _ := NewCipher(bytes.Repeat([]byte{8}, 32))
	if _, err := other.Decrypt(enc); err == nil {
		t.Fatal("wrong key must fail")
	}
}

func TestNewCipherFromBase64(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	if _, err := NewCipherFromBase64(key); err != nil {
		t.Fatalf("valid key rejected: %v", err)
	}
	if _, err := NewCipherFromBase64(base64.StdEncoding.EncodeToString([]byte("short"))); err == nil {
		t.Fatal("short key must be rejected")
	}
	if _, err := NewCipherFromBase64("not base64 !!"); err == nil {
		t.Fatal("invalid base64 must be rejected")
	}
}

func TestCipherAADSeparatesPurposes(t *testing.T) {
	c := newTestCipher(t)
	enc, _ := c.EncryptWithAAD([]byte("ticket"), []byte("purpose-a"))
	if _, err := c.DecryptWithAAD(enc, []byte("purpose-b")); err == nil {
		t.Fatal("different aad must fail")
	}
	if _, err := c.Decrypt(enc); err == nil {
		t.Fatal("nil aad must not open a value sealed with aad")
	}
	got, err := c.DecryptWithAAD(enc, []byte("purpose-a"))
	if err != nil || string(got) != "ticket" {
		t.Fatalf("same aad must open: %v %q", err, got)
	}
}
