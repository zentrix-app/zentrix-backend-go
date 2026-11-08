// Command encrypt-sso-secret encrypts a broker's OIDC client secret for
// tenants.sso_client_secret_enc, using the same DATA_ENCRYPTION_KEY as auth-svc.
//
//	DATA_ENCRYPTION_KEY=... go run ./cmd/encrypt-sso-secret < secret.txt
//
// The secret is read from stdin so it does not end up in shell history.
package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/sso"
)

func main() {
	c, err := security.NewCipherFromBase64(os.Getenv("DATA_ENCRYPTION_KEY"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "DATA_ENCRYPTION_KEY:", err)
		os.Exit(1)
	}

	fmt.Fprint(os.Stderr, "client secret: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	secret := strings.TrimSpace(line)
	if secret == "" {
		fmt.Fprintln(os.Stderr, "empty secret", err)
		os.Exit(1)
	}

	enc, err := c.EncryptWithAAD([]byte(secret), sso.ClientSecretAAD)
	if err != nil {
		fmt.Fprintln(os.Stderr, "encrypt:", err)
		os.Exit(1)
	}
	fmt.Fprintln(os.Stderr)
	fmt.Println(enc)
}
