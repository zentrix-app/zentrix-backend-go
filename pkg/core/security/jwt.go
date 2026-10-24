package security

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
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

// NewJWTManager creates a new JWTManager
func NewJWTManager(cfg JWTConfig) *JWTManager {
	if cfg.AccessExpiry <= 0 {
		cfg.AccessExpiry = 60 * time.Minute
	}
	if cfg.RefreshExpiry <= 0 {
		cfg.RefreshExpiry = 7 * 24 * time.Hour
	}
	return &JWTManager{cfg: cfg}
}

// GenerateAccessToken generates an access token for user
func (m *JWTManager) GenerateAccessToken(userID uint) (string, error) {
	token := jwt.New(jwt.SigningMethodHS256)
	claims := token.Claims.(jwt.MapClaims)
	claims["iss"] = m.cfg.KeyID
	claims["user_id"] = userID
	claims["token_type"] = "access"
	claims["exp"] = time.Now().Add(m.cfg.AccessExpiry).Unix()

	return token.SignedString([]byte(m.cfg.SecretKey))
}

// GenerateRefreshToken generates a refresh token for user
func (m *JWTManager) GenerateRefreshToken(userID uint) (string, error) {
	token := jwt.New(jwt.SigningMethodHS256)
	claims := token.Claims.(jwt.MapClaims)
	claims["iss"] = m.cfg.KeyID
	claims["user_id"] = userID
	claims["token_type"] = "refresh"
	claims["exp"] = time.Now().Add(m.cfg.RefreshExpiry).Unix()

	return token.SignedString([]byte(m.cfg.SecretKey))
}

// ParseClaims parses and validates token string against configured secret
func (m *JWTManager) ParseClaims(tokenString string) (jwt.MapClaims, error) {
	tokenString = strings.TrimPrefix(tokenString, "Bearer ")
	tokenString = strings.TrimSpace(tokenString)
	if tokenString == "" {
		return nil, errors.New("empty token")
	}

	token, err := jwt.Parse(tokenString, func(t *jwt.Token) (interface{}, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return []byte(m.cfg.SecretKey), nil
	})
	if err != nil {
		return nil, err
	}

	if claims, ok := token.Claims.(jwt.MapClaims); ok && token.Valid {
		return claims, nil
	}
	return nil, errors.New("invalid token")
}

// ExtractUserID extracts user_id from token claims
func (m *JWTManager) ExtractUserID(tokenString string) (uint, error) {
	claims, err := m.ParseClaims(tokenString)
	if err != nil {
		return 0, err
	}
	rawID, ok := claims["user_id"]
	if !ok {
		return 0, errors.New("user_id not present in claims")
	}
	switch v := rawID.(type) {
	case float64:
		return uint(v), nil
	case int64:
		return uint(v), nil
	case uint:
		return v, nil
	default:
		return 0, errors.New("invalid user_id claim type")
	}
}
