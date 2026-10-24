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

// GenerateAdminAccessToken generates an access token for an admin operator
func (m *JWTManager) GenerateAdminAccessToken(adminID string, role string) (string, error) {
	token := jwt.New(jwt.SigningMethodHS256)
	claims := token.Claims.(jwt.MapClaims)
	claims["iss"] = m.cfg.KeyID
	claims["admin_id"] = adminID
	claims["sub"] = adminID
	claims["role"] = role
	claims["token_type"] = "admin_access"
	claims["exp"] = time.Now().Add(m.cfg.AccessExpiry).Unix()

	return token.SignedString([]byte(m.cfg.SecretKey))
}

// GenerateAdminRefreshToken generates a refresh token for an admin operator
func (m *JWTManager) GenerateAdminRefreshToken(adminID string, role string) (string, error) {
	token := jwt.New(jwt.SigningMethodHS256)
	claims := token.Claims.(jwt.MapClaims)
	claims["iss"] = m.cfg.KeyID
	claims["admin_id"] = adminID
	claims["sub"] = adminID
	claims["role"] = role
	claims["token_type"] = "admin_refresh"
	claims["exp"] = time.Now().Add(m.cfg.RefreshExpiry).Unix()

	return token.SignedString([]byte(m.cfg.SecretKey))
}

// ExtractAdminClaims extracts admin_id and role from token claims
func (m *JWTManager) ExtractAdminClaims(tokenString string) (adminID string, role string, err error) {
	claims, err := m.ParseClaims(tokenString)
	if err != nil {
		return "", "", err
	}
	id, _ := claims["admin_id"].(string)
	if id == "" {
		id, _ = claims["sub"].(string)
	}
	if id == "" {
		return "", "", errors.New("admin_id not present in claims")
	}
	r, _ := claims["role"].(string)
	return id, r, nil
}

// CallerClaims encapsulates either a regular user identity or an admin operator identity.
type CallerClaims struct {
	UserID    uint   `json:"user_id,omitempty"`
	AdminID   string `json:"admin_id,omitempty"`
	AdminRole string `json:"admin_role,omitempty"`
	IsAdmin   bool   `json:"is_admin"`
}

// ExtractCaller identifies whether the token belongs to an admin or a user, and extracts identity claims.
func (m *JWTManager) ExtractCaller(tokenString string) (*CallerClaims, error) {
	claims, err := m.ParseClaims(tokenString)
	if err != nil {
		return nil, err
	}

	res := &CallerClaims{}
	if adminID, _ := claims["admin_id"].(string); adminID != "" {
		res.AdminID = adminID
		res.IsAdmin = true
		res.AdminRole, _ = claims["role"].(string)
		return res, nil
	}
	if role, _ := claims["role"].(string); role != "" {
		res.AdminRole = role
		res.IsAdmin = true
		if sub, _ := claims["sub"].(string); sub != "" {
			res.AdminID = sub
		}
		return res, nil
	}

	if rawID, ok := claims["user_id"]; ok {
		switch v := rawID.(type) {
		case float64:
			res.UserID = uint(v)
		case int64:
			res.UserID = uint(v)
		case uint:
			res.UserID = v
		default:
			return nil, errors.New("invalid user_id claim type")
		}
		return res, nil
	}

	return nil, errors.New("neither user_id nor admin_id present in claims")
}
