package security

import (
	"bytes"
	"testing"
)

func TestAESGCMRoundTrip(t *testing.T) {
	cipher, err := NewAESGCMCipher([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	plaintext := []byte("a sensitive Binance API secret")
	encrypted, err := cipher.Encrypt(plaintext)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains([]byte(encrypted), plaintext) {
		t.Fatal("ciphertext contains plaintext")
	}
	decrypted, err := cipher.Decrypt(encrypted)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decrypted, plaintext) {
		t.Fatalf("decrypted value = %q", decrypted)
	}
}

func TestAESGCMRejectsInvalidKeyAndTampering(t *testing.T) {
	if _, err := NewAESGCMCipher([]byte("too-short")); err == nil {
		t.Fatal("expected invalid key length error")
	}
	cipher, err := NewAESGCMCipher(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := cipher.Encrypt([]byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	index := len(encrypted) / 2
	original := encrypted[index]
	replacement := byte('A')
	if original == replacement {
		replacement = 'B'
	}
	encrypted = encrypted[:index] + string(replacement) + encrypted[index+1:]
	if _, err := cipher.Decrypt(encrypted); err == nil {
		t.Fatal("expected authentication failure")
	}
}
