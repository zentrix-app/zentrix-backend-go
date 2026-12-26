package http

import (
	"encoding/base64"
	"math/big"
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
)

// jwksHandler godoc
// @Summary JSON Web Key Set
// @Description Public RSA key that verifies auth-svc RS256 tokens. Served at /.well-known/jwks.json, without the /api/v1 prefix.
// @Tags System
// @Produce json
// @Success 200 {object} map[string]any "JWKS"
// @Router /.well-known/jwks.json [get]
func jwksHandler(jwtManager *security.JWTManager) echo.HandlerFunc {
	keys := []map[string]string{}
	if pub := jwtManager.PublicKey(); pub != nil {
		key := map[string]string{
			"kty": "RSA",
			"use": "sig",
			"alg": "RS256",
			"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
		}
		// Tokens carry a kid header only when KeyID is set.
		if kid := jwtManager.KeyID(); kid != "" {
			key["kid"] = kid
		}
		keys = append(keys, key)
	}
	body := map[string]any{"keys": keys}
	return func(c echo.Context) error {
		return c.JSON(http.StatusOK, body)
	}
}
