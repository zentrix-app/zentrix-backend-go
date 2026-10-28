package security

import (
	"crypto/rsa"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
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
	ErrEmptyToken     = errors.New("empty token")
	ErrInvalidToken   = errors.New("invalid token")
	ErrWrongTokenType = errors.New("unexpected token type")
	ErrMissingKey     = errors.New("jwt key is not configured")
	ErrCannotSign     = errors.New("jwt manager has no private key (verify-only)")
)

// JWTConfig holds JWT configuration. Tokens are signed with RS256: only
// auth-svc holds the private key, every other service (and Kong) verifies
// with the public key.
type JWTConfig struct {
	// PrivateKeyPEM signs tokens (auth-svc only). When set, its public half
	// is also used for verification and PublicKeyPEM may be empty.
	PrivateKeyPEM string `yaml:"-" json:"-"`
	// PublicKeyPEM verifies tokens (wallet-svc and other resource services).
	PublicKeyPEM string `yaml:"-" json:"-"`
	// KeyID is sent as both the "iss" claim (Kong consumer key) and the "kid" header.
	KeyID         string        `yaml:"keyId" json:"keyId"`
	AccessExpiry  time.Duration `yaml:"accessExpiry" json:"accessExpiry"`
	RefreshExpiry time.Duration `yaml:"refreshExpiry" json:"refreshExpiry"`
}

// JWTManager handles signing and validating JWT tokens
type JWTManager struct {
	cfg        JWTConfig
	privateKey *rsa.PrivateKey
	publicKey  *rsa.PublicKey
}

// NewJWTManager parses the configured keys. It fails when neither key is set,
// so a misconfigured service cannot start in an "accept nothing / sign nothing" limbo.
func NewJWTManager(cfg JWTConfig) (*JWTManager, error) {
	if cfg.AccessExpiry <= 0 {
		cfg.AccessExpiry = 60 * time.Minute
	}
	if cfg.RefreshExpiry <= 0 {
		cfg.RefreshExpiry = 7 * 24 * time.Hour
	}
	m := &JWTManager{cfg: cfg}

	if strings.TrimSpace(cfg.PrivateKeyPEM) != "" {
		key, err := jwt.ParseRSAPrivateKeyFromPEM([]byte(cfg.PrivateKeyPEM))
		if err != nil {
			return nil, fmt.Errorf("parse jwt private key: %w", err)
		}
		if key.N.BitLen() < 2048 {
			return nil, errors.New("jwt private key must be at least 2048 bits")
		}
		m.privateKey = key
		m.publicKey = &key.PublicKey
	}
	if strings.TrimSpace(cfg.PublicKeyPEM) != "" {
		key, err := jwt.ParseRSAPublicKeyFromPEM([]byte(cfg.PublicKeyPEM))
		if err != nil {
			return nil, fmt.Errorf("parse jwt public key: %w", err)
		}
		if m.privateKey != nil && !m.privateKey.PublicKey.Equal(key) {
			return nil, errors.New("jwt public key does not match the private key")
		}
		m.publicKey = key
	}
	if m.publicKey == nil {
		return nil, ErrMissingKey
	}
	return m, nil
}

// LoadPEM returns PEM content from an env value or, when that is empty, from a
// file path. Env values may use literal "\n" for line breaks.
func LoadPEM(value, path string) (string, error) {
	if v := strings.TrimSpace(value); v != "" {
		return strings.ReplaceAll(v, `\n`, "\n"), nil
	}
	if path == "" {
		return "", nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read key file %s: %w", path, err)
	}
	return string(data), nil
}

// UserTokenClaims identifies a trader / IB inside the tenant they logged in through.
// Role is a snapshot taken at login (an unlinked F2 becomes F1 after entering an
// F0 code), so services must authorize from the database, not from Role.
type UserTokenClaims struct {
	UserID       uint
	TenantID     uuid.UUID
	TenantUserID uuid.UUID
	Role         string
}

func (c UserTokenClaims) mapClaims(tokenType string) jwt.MapClaims {
	return jwt.MapClaims{
		"user_id":        c.UserID,
		"tenant_id":      c.TenantID.String(),
		"tenant_user_id": c.TenantUserID.String(),
		"role":           c.Role,
		"token_type":     tokenType,
	}
}

func (m *JWTManager) sign(claims jwt.MapClaims, expiry time.Duration) (string, error) {
	if m.privateKey == nil {
		return "", ErrCannotSign
	}
	now := time.Now()
	claims["iss"] = m.cfg.KeyID
	claims["iat"] = now.Unix()
	claims["exp"] = now.Add(expiry).Unix()
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	if m.cfg.KeyID != "" {
		token.Header["kid"] = m.cfg.KeyID
	}
	return token.SignedString(m.privateKey)
}

// GenerateAccessToken generates an access token for a user in a tenant
func (m *JWTManager) GenerateAccessToken(c UserTokenClaims) (string, error) {
	if err := c.validate(); err != nil {
		return "", err
	}
	return m.sign(c.mapClaims(TokenTypeAccess), m.cfg.AccessExpiry)
}

// GenerateRefreshToken generates a refresh token for a user in a tenant
func (m *JWTManager) GenerateRefreshToken(c UserTokenClaims) (string, error) {
	if err := c.validate(); err != nil {
		return "", err
	}
	return m.sign(c.mapClaims(TokenTypeRefresh), m.cfg.RefreshExpiry)
}

func (c UserTokenClaims) validate() error {
	if c.UserID == 0 || c.TenantID == uuid.Nil || c.TenantUserID == uuid.Nil {
		return errors.New("user token requires user_id, tenant_id and tenant_user_id")
	}
	return nil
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

// ParseClaims verifies signature, algorithm (RS256 only, so an HS256 token
// "signed" with the public key is rejected), expiry (required) and issuer.
// It does not check token_type; callers that need a specific type should use
// the Extract* helpers.
func (m *JWTManager) ParseClaims(tokenString string) (jwt.MapClaims, error) {
	if m == nil || m.publicKey == nil {
		return nil, ErrMissingKey
	}
	tokenString = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(tokenString), "Bearer "))
	if tokenString == "" {
		return nil, ErrEmptyToken
	}

	opts := []jwt.ParserOption{
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithExpirationRequired(),
	}
	if m.cfg.KeyID != "" {
		opts = append(opts, jwt.WithIssuer(m.cfg.KeyID))
	}

	claims := jwt.MapClaims{}
	token, err := jwt.ParseWithClaims(tokenString, claims, func(t *jwt.Token) (interface{}, error) {
		return m.publicKey, nil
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

// ExtractRefreshUser extracts the user identity from a user refresh token.
func (m *JWTManager) ExtractRefreshUser(tokenString string) (*UserTokenClaims, error) {
	claims, _, err := m.parseTyped(tokenString, TokenTypeRefresh)
	if err != nil {
		return nil, err
	}
	return userFromClaims(claims)
}

// ExtractAdminClaims extracts admin_id and role from an admin access token.
func (m *JWTManager) ExtractAdminClaims(tokenString string) (adminID string, role string, err error) {
	claims, _, err := m.parseTyped(tokenString, TokenTypeAdminAccess)
	if err != nil {
		return "", "", err
	}
	return adminFromClaims(claims)
}

// ExtractAdminRefreshClaims extracts admin_id and role from an admin refresh token.
func (m *JWTManager) ExtractAdminRefreshClaims(tokenString string) (adminID string, role string, err error) {
	claims, _, err := m.parseTyped(tokenString, TokenTypeAdminRefresh)
	if err != nil {
		return "", "", err
	}
	return adminFromClaims(claims)
}

// TokenType returns the verified token_type of a token (for routing a refresh
// token to the user or admin flow).
func (m *JWTManager) TokenType(tokenString string) (string, error) {
	claims, err := m.ParseClaims(tokenString)
	if err != nil {
		return "", err
	}
	t, _ := claims["token_type"].(string)
	return t, nil
}

// NewVerifierFromEnv builds a verify-only manager from AUTH_JWT_PUBLIC_KEY (PEM)
// or AUTH_JWT_PUBLIC_KEY_FILE, with AUTH_JWT_KEY_ID as issuer (default "zentrix-key").
func NewVerifierFromEnv() (*JWTManager, error) {
	pub, err := LoadPEM(os.Getenv("AUTH_JWT_PUBLIC_KEY"), os.Getenv("AUTH_JWT_PUBLIC_KEY_FILE"))
	if err != nil {
		return nil, err
	}
	if pub == "" {
		return nil, fmt.Errorf("%w: set AUTH_JWT_PUBLIC_KEY_FILE (make jwt-keys)", ErrMissingKey)
	}
	keyID := os.Getenv("AUTH_JWT_KEY_ID")
	if keyID == "" {
		keyID = "zentrix-key"
	}
	return NewJWTManager(JWTConfig{PublicKeyPEM: pub, KeyID: keyID})
}

// CallerClaims encapsulates either a regular user identity or an admin operator identity.
type CallerClaims struct {
	UserID       uint      `json:"user_id,omitempty"`
	TenantID     uuid.UUID `json:"tenant_id,omitempty"`
	TenantUserID uuid.UUID `json:"tenant_user_id,omitempty"`
	// TenantRole is the F0/F1/F2 snapshot from login; do not authorize with it.
	TenantRole string `json:"tenant_role,omitempty"`
	AdminID    string `json:"admin_id,omitempty"`
	AdminRole  string `json:"admin_role,omitempty"`
	IsAdmin    bool   `json:"is_admin"`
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

	user, err := userFromClaims(claims)
	if err != nil {
		return nil, err
	}
	return &CallerClaims{
		UserID:       user.UserID,
		TenantID:     user.TenantID,
		TenantUserID: user.TenantUserID,
		TenantRole:   user.Role,
	}, nil
}

func userFromClaims(claims jwt.MapClaims) (*UserTokenClaims, error) {
	userID, err := userIDFromClaims(claims)
	if err != nil {
		return nil, err
	}
	tenantID, err := uuidClaim(claims, "tenant_id")
	if err != nil {
		return nil, err
	}
	tenantUserID, err := uuidClaim(claims, "tenant_user_id")
	if err != nil {
		return nil, err
	}
	role, _ := claims["role"].(string)
	return &UserTokenClaims{UserID: userID, TenantID: tenantID, TenantUserID: tenantUserID, Role: role}, nil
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

func uuidClaim(claims jwt.MapClaims, name string) (uuid.UUID, error) {
	raw, _ := claims[name].(string)
	id, err := uuid.Parse(raw)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, fmt.Errorf("invalid %s claim", name)
	}
	return id, nil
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
