package security

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
)

const (
	// KeySize is the required byte length for an AES-256 key.
	KeySize = 32

	// cipherVersion prefixes every ciphertext so the key or algorithm can be
	// rotated later without guessing how an old value was encrypted.
	cipherVersion = "v1:"
)

var (
	ErrInvalidCipherKey  = errors.New("encryption key must be 32 bytes (base64 encoded)")
	ErrInvalidCiphertext = errors.New("invalid ciphertext")
)

// Cipher encrypts secrets stored in the database (e.g. Tenant.SsoClientSecretEnc)
// with AES-256-GCM. Output format: "v1:" + base64(nonce || ciphertext || tag).
type Cipher struct {
	aead cipher.AEAD
}

// NewCipherFromBase64 builds a Cipher from a base64 (std or raw URL) encoded 32-byte key.
func NewCipherFromBase64(encodedKey string) (*Cipher, error) {
	encodedKey = strings.TrimSpace(encodedKey)
	key, err := base64.StdEncoding.DecodeString(encodedKey)
	if err != nil {
		key, err = base64.RawURLEncoding.DecodeString(encodedKey)
	}
	if err != nil {
		return nil, ErrInvalidCipherKey
	}
	return NewCipher(key)
}

// NewCipher builds a Cipher from a raw 32-byte key.
func NewCipher(key []byte) (*Cipher, error) {
	if len(key) != KeySize {
		return nil, ErrInvalidCipherKey
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Cipher{aead: aead}, nil
}

// Encrypt seals plaintext with a random nonce.
func (c *Cipher) Encrypt(plaintext []byte) (string, error) {
	return c.EncryptWithAAD(plaintext, nil)
}

// Decrypt opens a value produced by Encrypt. Any tampering fails.
func (c *Cipher) Decrypt(value string) ([]byte, error) {
	return c.DecryptWithAAD(value, nil)
}

// EncryptWithAAD binds the ciphertext to aad (e.g. a purpose label), so a value
// sealed for one purpose cannot be opened as another even with the same key.
func (c *Cipher) EncryptWithAAD(plaintext, aad []byte) (string, error) {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := c.aead.Seal(nonce, nonce, plaintext, aad)
	return cipherVersion + base64.RawURLEncoding.EncodeToString(sealed), nil
}

// DecryptWithAAD opens a value produced by EncryptWithAAD with the same aad.
func (c *Cipher) DecryptWithAAD(value string, aad []byte) ([]byte, error) {
	encoded, ok := strings.CutPrefix(value, cipherVersion)
	if !ok {
		return nil, ErrInvalidCiphertext
	}
	sealed, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, ErrInvalidCiphertext
	}
	nonceSize := c.aead.NonceSize()
	if len(sealed) < nonceSize+c.aead.Overhead() {
		return nil, ErrInvalidCiphertext
	}
	plaintext, err := c.aead.Open(nil, sealed[:nonceSize], sealed[nonceSize:], aad)
	if err != nil {
		return nil, ErrInvalidCiphertext
	}
	return plaintext, nil
}
