// Package jwttest provides RS256 key pairs for tests in any service.
package jwttest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"testing"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
)

// KeyID matches the default issuer used by services.
const KeyID = security.DefaultKeyID

// Pair holds a signer (auth-svc side) and a verifier (resource service side).
type Pair struct {
	Signer       *security.JWTManager
	Verifier     *security.JWTManager
	PublicKeyPEM string
}

// NewPair generates a fresh 2048-bit key pair.
func NewPair(t testing.TB) *Pair {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, security.MinRSABitLength)
	if err != nil {
		t.Fatal(err)
	}
	privPEM := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	pubDER, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	pubPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))

	signer, err := security.NewJWTManager(security.JWTConfig{PrivateKeyPEM: privPEM, KeyID: KeyID})
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := security.NewJWTManager(security.JWTConfig{PublicKeyPEM: pubPEM, KeyID: KeyID})
	if err != nil {
		t.Fatal(err)
	}
	return &Pair{Signer: signer, Verifier: verifier, PublicKeyPEM: pubPEM}
}

// AdminToken returns a valid admin access token.
func (p *Pair) AdminToken(t testing.TB) string {
	t.Helper()
	tok, err := p.Signer.GenerateAdminAccessToken("adm-test", "OPERATOR")
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// UserToken returns a valid trader access token for an arbitrary membership.
func (p *Pair) UserToken(t testing.TB) string {
	t.Helper()
	tok, err := p.Signer.GenerateAccessToken(security.UserTokenClaims{
		UserID: 1, TenantID: uuid.New(), TenantUserID: uuid.New(), Role: "F2",
	})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}
