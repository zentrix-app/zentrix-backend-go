// Command admin-totp-secret prints an otpauth URI (stderr) and the admins.totp_secret_enc value (stdout).
package main

import (
	"fmt"
	"os"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/service"
)

const issuer = "Zentrix"

func main() {
	if len(os.Args) != 2 || os.Args[1] == "" {
		fmt.Fprintln(os.Stderr, "usage: DATA_ENCRYPTION_KEY=... admin-totp-secret <admin-email>")
		os.Exit(2)
	}
	c, err := security.NewCipherFromBase64(os.Getenv("DATA_ENCRYPTION_KEY"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "DATA_ENCRYPTION_KEY:", err)
		os.Exit(1)
	}

	secret, err := security.GenerateTOTPSecret()
	if err != nil {
		fmt.Fprintln(os.Stderr, "generate secret:", err)
		os.Exit(1)
	}
	enc, err := c.EncryptWithAAD([]byte(secret), service.AdminTOTPSecretAAD)
	if err != nil {
		fmt.Fprintln(os.Stderr, "encrypt:", err)
		os.Exit(1)
	}

	fmt.Fprintln(os.Stderr, "scan into the authenticator app:")
	fmt.Fprintln(os.Stderr, security.TOTPProvisioningURI(issuer, os.Args[1], secret))
	fmt.Println(enc)
}
