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

	// DefaultAccessExpiry is the default duration an access token remains valid.
	DefaultAccessExpiry = 60 * time.Minute
	// DefaultRefreshExpiry is the default duration a refresh token remains valid.
	DefaultRefreshExpiry = 7 * 24 * time.Hour
	// DefaultKeyID is the default issuer and kid for internal services.
	DefaultKeyID = "zentrix-key"
	// MinRSABitLength is the minimum acceptable bit length for RSA signing keys.
	MinRSABitLength = 2048
	// maxSafeJSONInteger is the maximum integer representable exactly in float64 (2^53).
	maxSafeJSONInteger = 1 << 53
)

const (
	claimUserID       = "user_id"
	claimTenantID     = "tenant_id"
	claimTenantUserID = "tenant_user_id"
	claimRole         = "role"
	claimTokenType    = "token_type"
	claimAdminID      = "admin_id"
	claimSub          = "sub"
	claimJWTID        = "jti"
	claimSessionID    = "sid"
	claimIssuer       = "iss"
	claimIssuedAt     = "iat"
	claimExpiresAt    = "exp"
	headerKeyID       = "kid"
)

var (
	ErrEmptyToken     = errors.New("empty token")
	ErrInvalidToken   = errors.New("invalid token")
	ErrWrongTokenType = errors.New("unexpected token type")
	ErrMissingKey     = errors.New("jwt key is not configured")
	ErrCannotSign     = errors.New("jwt manager has no private key (verify-only)")
)

// JWTConfig holds JWT configuration. Tokens are signed with RS256: only
// auth-svc holds the private key, every other service verifies
// with the public key.
type JWTConfig struct {
	// PrivateKeyPEM signs tokens (auth-svc only). When set, its public half
	// is also used for verification and PublicKeyPEM may be empty.
	PrivateKeyPEM string `yaml:"-" json:"-"`
	// PublicKeyPEM verifies tokens (wallet-svc and other resource services).
	PublicKeyPEM string `yaml:"-" json:"-"`
	// KeyID is sent as both the "iss" claim and the "kid" header.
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
		cfg.AccessExpiry = DefaultAccessExpiry
	}
	if cfg.RefreshExpiry <= 0 {
		cfg.RefreshExpiry = DefaultRefreshExpiry
	}
	m := &JWTManager{cfg: cfg}

	if strings.TrimSpace(cfg.PrivateKeyPEM) != "" {
		key, err := jwt.ParseRSAPrivateKeyFromPEM([]byte(cfg.PrivateKeyPEM))
		if err != nil {
			return nil, fmt.Errorf("parse jwt private key: %w", err)
		}
		if key.N.BitLen() < MinRSABitLength {
			return nil, fmt.Errorf("jwt private key must be at least %d bits", MinRSABitLength)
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
	// SessionID links a refresh token to the login it descends from; access tokens ignore it.
	SessionID string
}

func (c UserTokenClaims) mapClaims(tokenType string) jwt.MapClaims {
	return jwt.MapClaims{
		claimUserID:       c.UserID,
		claimTenantID:     c.TenantID.String(),
		claimTenantUserID: c.TenantUserID.String(),
		claimRole:         c.Role,
		claimTokenType:    tokenType,
	}
}

func (m *JWTManager) sign(claims jwt.MapClaims, expiry time.Duration) (string, error) {
	if m.privateKey == nil {
		return "", ErrCannotSign
	}
	now := time.Now()
	claims[claimIssuer] = m.cfg.KeyID
	claims[claimIssuedAt] = now.Unix()
	claims[claimExpiresAt] = now.Add(expiry).Unix()
	if _, ok := claims[claimJWTID]; !ok {
		claims[claimJWTID] = uuid.NewString()
	}
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	if m.cfg.KeyID != "" {
		token.Header[headerKeyID] = m.cfg.KeyID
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
	claims := c.mapClaims(TokenTypeRefresh)
	if c.SessionID != "" {
		claims[claimSessionID] = c.SessionID
	}
	return m.sign(claims, m.cfg.RefreshExpiry)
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
		claimAdminID:   adminID,
		claimSub:       adminID,
		claimRole:      role,
		claimTokenType: TokenTypeAdminAccess,
	}, m.cfg.AccessExpiry)
}

// GenerateAdminRefreshToken generates a refresh token for an admin operator; rotation passes the sessionID it continues.
func (m *JWTManager) GenerateAdminRefreshToken(adminID string, role string, sessionID ...string) (string, error) {
	claims := jwt.MapClaims{
		claimAdminID:   adminID,
		claimSub:       adminID,
		claimRole:      role,
		claimTokenType: TokenTypeAdminRefresh,
	}
	if len(sessionID) > 0 && sessionID[0] != "" {
		claims[claimSessionID] = sessionID[0]
	}
	return m.sign(claims, m.cfg.RefreshExpiry)
}

// PublicKey returns the RSA public key used for verification, or nil if none configured.
func (m *JWTManager) PublicKey() *rsa.PublicKey {
	if m == nil {
		return nil
	}
	return m.publicKey
}

// KeyID returns the configured key identifier.
func (m *JWTManager) KeyID() string {
	if m == nil {
		return ""
	}
	return m.cfg.KeyID
}

// ParseClaims verifies signature, algorithm (RS256 only, so an HS256 token
// "signed" with the public key is rejected), expiry (required) and issuer.
// It does not check token_type; callers that need a specific type should use
// the Extract* helpers.
func (m *JWTManager) ParseClaims(tokenString string) (jwt.MapClaims, error) {
	if m == nil || m.publicKey == nil {
		return nil, ErrMissingKey
	}
	return m.parseCompact(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(tokenString), "Bearer ")))
}

// parseCompact verifies a compact JWT exactly as given, without any normalization.
func (m *JWTManager) parseCompact(tokenString string) (jwt.MapClaims, error) {
	if m == nil || m.publicKey == nil {
		return nil, ErrMissingKey
	}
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
	tokenType, _ := claims[claimTokenType].(string)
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

// ExtractAdminRefreshClaims extracts admin_id and role from an admin refresh token.
func (m *JWTManager) ExtractAdminRefreshClaims(tokenString string) (adminID string, role string, err error) {
	claims, _, err := m.parseTyped(tokenString, TokenTypeAdminRefresh)
	if err != nil {
		return "", "", err
	}
	return adminFromClaims(claims)
}

// RefreshClaims is the verified content of a user or admin refresh token.
type RefreshClaims struct {
	TokenType string
	// ID is the jti claim; revocation must key on it, never on the raw token string.
	ID string
	// SessionID is shared by every token rotated from one login; the first token's own jti starts it.
	SessionID string
	ExpiresAt time.Time
	IssuedAt  time.Time        // zero when the token has no iat
	User      *UserTokenClaims // set for TokenTypeRefresh
	AdminID   string           // set for TokenTypeAdminRefresh
	AdminRole string
}

// ParseRefreshToken strictly verifies a raw refresh token: no "Bearer " prefix or whitespace, jti required.
func (m *JWTManager) ParseRefreshToken(tokenString string) (*RefreshClaims, error) {
	if tokenString != strings.TrimSpace(tokenString) || strings.HasPrefix(tokenString, "Bearer ") {
		return nil, ErrInvalidToken
	}
	claims, err := m.parseCompact(tokenString)
	if err != nil {
		return nil, err
	}
	jti, _ := claims[claimJWTID].(string)
	if jti == "" {
		return nil, fmt.Errorf("%w: missing jti", ErrInvalidToken)
	}
	exp, err := claims.GetExpirationTime()
	if err != nil || exp == nil {
		return nil, fmt.Errorf("%w: missing exp", ErrInvalidToken)
	}
	tokenType, _ := claims[claimTokenType].(string)
	sessionID, _ := claims[claimSessionID].(string)
	if sessionID == "" {
		sessionID = jti
	}
	out := &RefreshClaims{TokenType: tokenType, ID: jti, SessionID: sessionID, ExpiresAt: exp.Time, IssuedAt: issuedAt(claims)}
	switch tokenType {
	case TokenTypeRefresh:
		if out.User, err = userFromClaims(claims); err != nil {
			return nil, err
		}
	case TokenTypeAdminRefresh:
		if out.AdminID, out.AdminRole, err = adminFromClaims(claims); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("%w: %q", ErrWrongTokenType, tokenType)
	}
	return out, nil
}

// TokenType returns the verified token_type of a token (for routing a refresh
// token to the user or admin flow).
func (m *JWTManager) TokenType(tokenString string) (string, error) {
	claims, err := m.ParseClaims(tokenString)
	if err != nil {
		return "", err
	}
	t, _ := claims[claimTokenType].(string)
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
		keyID = DefaultKeyID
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
	// IssuedAt is the iat claim in whole seconds; zero when the token has none.
	IssuedAt time.Time `json:"-"`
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
		return &CallerClaims{AdminID: adminID, AdminRole: role, IsAdmin: true, IssuedAt: issuedAt(claims)}, nil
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
		IssuedAt:     issuedAt(claims),
	}, nil
}

func issuedAt(claims jwt.MapClaims) time.Time {
	iat, err := claims.GetIssuedAt()
	if err != nil || iat == nil {
		return time.Time{}
	}
	return iat.Time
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
	role, _ := claims[claimRole].(string)
	return &UserTokenClaims{UserID: userID, TenantID: tenantID, TenantUserID: tenantUserID, Role: role}, nil
}

func userIDFromClaims(claims jwt.MapClaims) (uint, error) {
	rawID, ok := claims[claimUserID]
	if !ok {
		return 0, errors.New("user_id not present in claims")
	}
	// MapClaims decodes JSON numbers as float64, which is exact up to 2^53.
	v, ok := rawID.(float64)
	if !ok || v <= 0 || v != math.Trunc(v) || v > maxSafeJSONInteger {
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
	id, _ := claims[claimAdminID].(string)
	if id == "" {
		id, _ = claims[claimSub].(string)
	}
	if id == "" {
		return "", "", errors.New("admin_id not present in claims")
	}
	role, _ := claims[claimRole].(string)
	return id, role, nil
}
