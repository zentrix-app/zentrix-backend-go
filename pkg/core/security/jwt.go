package security

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Token types carried in the "token_type" claim. Every parse path checks this
// claim so a refresh token can never be replayed as an access token.
const (
	TokenTypeAccess       = "access"
	TokenTypeRefresh      = "refresh"
	TokenTypeAdminAccess  = "admin_access"
	TokenTypeAdminRefresh = "admin_refresh"
)

var (
	ErrEmptyToken       = errors.New("empty token")
	ErrInvalidToken     = errors.New("invalid token")
	ErrWrongTokenType   = errors.New("unexpected token type")
	ErrMissingSecretKey = errors.New("jwt secret key is not configured")
)

// JWTConfig holds JWT configuration
type JWTConfig struct {
	SecretKey     string        `yaml:"secretKey" json:"secretKey"`
	KeyID         string        `yaml:"keyId" json:"keyId"`
	AccessExpiry  time.Duration `yaml:"accessExpiry" json:"accessExpiry"`
	RefreshExpiry time.Duration `yaml:"refreshExpiry" json:"refreshExpiry"`
}

// JWTManager handles signing and validating JWT tokens
type JWTManager struct {
	cfg JWTConfig
}

// NewJWTManager creates a new JWTManager. A manager without a secret key refuses
// to sign or validate anything, so a missing secret fails closed.
func NewJWTManager(cfg JWTConfig) *JWTManager {
	if cfg.AccessExpiry <= 0 {
		cfg.AccessExpiry = 60 * time.Minute
	}
	if cfg.RefreshExpiry <= 0 {
		cfg.RefreshExpiry = 7 * 24 * time.Hour
	}
	return &JWTManager{cfg: cfg}
}

func (m *JWTManager) sign(claims jwt.MapClaims, expiry time.Duration) (string, error) {
	if m.cfg.SecretKey == "" {
		return "", ErrMissingSecretKey
	}
	now := time.Now()
	claims["iss"] = m.cfg.KeyID
	claims["iat"] = now.Unix()
	claims["exp"] = now.Add(expiry).Unix()
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(m.cfg.SecretKey))
}

// GenerateAccessToken generates an access token for user
func (m *JWTManager) GenerateAccessToken(userID uint) (string, error) {
	return m.sign(jwt.MapClaims{"user_id": userID, "token_type": TokenTypeAccess}, m.cfg.AccessExpiry)
}

// GenerateRefreshToken generates a refresh token for user
func (m *JWTManager) GenerateRefreshToken(userID uint) (string, error) {
	return m.sign(jwt.MapClaims{"user_id": userID, "token_type": TokenTypeRefresh}, m.cfg.RefreshExpiry)
}

// GenerateAdminAccessToken generates an access token for an admin operator
func (m *JWTManager) GenerateAdminAccessToken(adminID string, role string) (string, error) {
	return m.sign(jwt.MapClaims{
		"admin_id":   adminID,
		"sub":        adminID,
		"role":       role,
		"token_type": TokenTypeAdminAccess,
	}, m.cfg.AccessExpiry)
}

// GenerateAdminRefreshToken generates a refresh token for an admin operator
func (m *JWTManager) GenerateAdminRefreshToken(adminID string, role string) (string, error) {
	return m.sign(jwt.MapClaims{
		"admin_id":   adminID,
		"sub":        adminID,
		"role":       role,
		"token_type": TokenTypeAdminRefresh,
	}, m.cfg.RefreshExpiry)
}

// ParseClaims verifies signature, algorithm, expiry (required) and issuer.
// It does not check token_type; callers that need a specific type should use
// the Extract* helpers.
func (m *JWTManager) ParseClaims(tokenString string) (jwt.MapClaims, error) {
	if m.cfg.SecretKey == "" {
		return nil, ErrMissingSecretKey
	}
	tokenString = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(tokenString), "Bearer "))
	if tokenString == "" {
		return nil, ErrEmptyToken
	}

	opts := []jwt.ParserOption{
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithExpirationRequired(),
	}
	if m.cfg.KeyID != "" {
		opts = append(opts, jwt.WithIssuer(m.cfg.KeyID))
	}

	claims := jwt.MapClaims{}
	token, err := jwt.ParseWithClaims(tokenString, claims, func(t *jwt.Token) (interface{}, error) {
		return []byte(m.cfg.SecretKey), nil
	}, opts...)
	if err != nil {
		return nil, err
	}
	if !token.Valid {
		return nil, ErrInvalidToken
	}
	return claims, nil
}

// parseTyped parses the token and requires its token_type to be one of allowed.
func (m *JWTManager) parseTyped(tokenString string, allowed ...string) (jwt.MapClaims, string, error) {
	claims, err := m.ParseClaims(tokenString)
	if err != nil {
		return nil, "", err
	}
	tokenType, _ := claims["token_type"].(string)
	for _, t := range allowed {
		if tokenType == t {
			return claims, tokenType, nil
		}
	}
	return nil, "", fmt.Errorf("%w: %q", ErrWrongTokenType, tokenType)
}

// ExtractUserID extracts user_id from a user access token.
func (m *JWTManager) ExtractUserID(tokenString string) (uint, error) {
	claims, _, err := m.parseTyped(tokenString, TokenTypeAccess)
	if err != nil {
		return 0, err
	}
	return userIDFromClaims(claims)
}

// ExtractRefreshUserID extracts user_id from a user refresh token.
func (m *JWTManager) ExtractRefreshUserID(tokenString string) (uint, error) {
	claims, _, err := m.parseTyped(tokenString, TokenTypeRefresh)
	if err != nil {
		return 0, err
	}
	return userIDFromClaims(claims)
}

// ExtractAdminClaims extracts admin_id and role from an admin access token.
func (m *JWTManager) ExtractAdminClaims(tokenString string) (adminID string, role string, err error) {
	claims, _, err := m.parseTyped(tokenString, TokenTypeAdminAccess)
	if err != nil {
		return "", "", err
	}
	return adminFromClaims(claims)
}

// CallerClaims encapsulates either a regular user identity or an admin operator identity.
type CallerClaims struct {
	UserID    uint   `json:"user_id,omitempty"`
	AdminID   string `json:"admin_id,omitempty"`
	AdminRole string `json:"admin_role,omitempty"`
	IsAdmin   bool   `json:"is_admin"`
}

// ExtractCaller identifies the caller of an access token. Only "access" and
// "admin_access" tokens are accepted; admin status comes from token_type alone.
func (m *JWTManager) ExtractCaller(tokenString string) (*CallerClaims, error) {
	claims, tokenType, err := m.parseTyped(tokenString, TokenTypeAccess, TokenTypeAdminAccess)
	if err != nil {
		return nil, err
	}

	if tokenType == TokenTypeAdminAccess {
		adminID, role, err := adminFromClaims(claims)
		if err != nil {
			return nil, err
		}
		return &CallerClaims{AdminID: adminID, AdminRole: role, IsAdmin: true}, nil
	}

	userID, err := userIDFromClaims(claims)
	if err != nil {
		return nil, err
	}
	return &CallerClaims{UserID: userID}, nil
}

func userIDFromClaims(claims jwt.MapClaims) (uint, error) {
	rawID, ok := claims["user_id"]
	if !ok {
		return 0, errors.New("user_id not present in claims")
	}
	// MapClaims decodes JSON numbers as float64, which is exact up to 2^53.
	v, ok := rawID.(float64)
	if !ok || v <= 0 || v != math.Trunc(v) || v > 1<<53 {
		return 0, errors.New("invalid user_id claim")
	}
	return uint(v), nil
}

func adminFromClaims(claims jwt.MapClaims) (string, string, error) {
	id, _ := claims["admin_id"].(string)
	if id == "" {
		id, _ = claims["sub"].(string)
	}
	if id == "" {
		return "", "", errors.New("admin_id not present in claims")
	}
	role, _ := claims["role"].(string)
	return id, role, nil
}
