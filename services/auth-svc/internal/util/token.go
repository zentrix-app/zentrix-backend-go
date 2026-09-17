package util

import (
	"errors"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/config"
)

// Generate AccessToken
func GenerateAccessToken(userID uint) (string, error) {
	// Get SecretKey from Config
	secretKey := config.GetSecretKey()
	// Create token
	token := jwt.New(jwt.SigningMethodHS256)

	// Set claims (iss = Kong credential key for JWT verification at gateway)
	claims := token.Claims.(jwt.MapClaims)
	claims["iss"] = config.GetJwtKeyId()
	claims["user_id"] = userID
	claims["token_type"] = "access"
	claims["exp"] = time.Now().Add(time.Minute * time.Duration(config.GetAccessTokenExpireMinute())).Unix()

	// Sign token
	tokenString, err := token.SignedString([]byte(secretKey))
	if err != nil {
		return "", err
	}

	return tokenString, nil
}

// Generate RefreshToken
func GenerateRefreshToken(userID uint) (string, error) {
	// Get SecretKey from Config
	secretKey := config.GetSecretKey()
	// Create token
	token := jwt.New(jwt.SigningMethodHS256)

	// Set claims (iss = Kong credential key for JWT verification at gateway)
	claims := token.Claims.(jwt.MapClaims)
	claims["iss"] = config.GetJwtKeyId()
	claims["user_id"] = userID
	claims["token_type"] = "refresh"
	claims["exp"] = time.Now().Add(time.Minute * time.Duration(config.GetRefreshTokenExpireMinute())).Unix()

	// Sign token
	tokenString, err := token.SignedString([]byte(secretKey))
	if err != nil {
		return "", err
	}

	return tokenString, nil
}

// ParseToken extracts the Bearer token from the Authorization header
func ParseToken(authHeader string) (string, string) {
	if strings.HasPrefix(authHeader, "Bearer ") {
		token := strings.TrimPrefix(authHeader, "Bearer ")
		parts := strings.Split(token, ".")
		if len(parts) == 2 {
			return parts[0], parts[1] // Return token and tokenb separately
		}
		return token, "" // Return just token if no tokenb present
	}
	return "", "" // Return empty strings if no valid Bearer token
}

// ParseTokenWithClaims parses JWT token and returns claims
func ParseTokenWithClaims(tokenString string, secretKey string) (jwt.MapClaims, error) {
	token, err := jwt.Parse(tokenString, func(token *jwt.Token) (interface{}, error) {
		// Validate signing method
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, errors.New("invalid signing method")
		}
		return []byte(secretKey), nil
	})

	if err != nil {
		return nil, err
	}

	if claims, ok := token.Claims.(jwt.MapClaims); ok && token.Valid {
		return claims, nil
	}

	return nil, errors.New("invalid token")
}

// GetUserIDFromToken extracts user ID from JWT token
func GetUserIDFromToken(ctx *fiber.Ctx, secretKey string) (uint, error) {
	// Get token from header
	token := ctx.Get("Authorization")
	if token == "" {
		return 0, errors.New("no token provided")
	}

	// Remove "Bearer " prefix
	token = strings.TrimPrefix(token, "Bearer ")

	// Parse token and get claims
	claims, err := ParseTokenWithClaims(token, secretKey)
	if err != nil {
		return 0, err
	}

	// Get user id from claims
	userID, ok := claims["user_id"].(float64) // JWT numbers are float64
	if !ok {
		return 0, errors.New("invalid token claims: user_id not found")
	}

	return uint(userID), nil
}

// ParseRefreshToken parses and validates a refresh token
func ParseRefreshToken(tokenString string, secretKey string) (uint, error) {
	claims, err := ParseTokenWithClaims(tokenString, secretKey)
	if err != nil {
		return 0, err
	}
	// Validate token type
	if claims["token_type"] != "refresh" {
		return 0, errors.New("invalid token type")
	}

	userID, ok := claims["user_id"].(float64) // JWT numbers are float64
	if !ok {
		return 0, errors.New("invalid token claims: user_id not found")
	}

	return uint(userID), nil
}

// Validate the input of logout information
func ConvertTokenInfor(token string) (uint, time.Duration, error) {
	
	if token == "" {
		return 0, 0, errors.New("no token provided")
	}

	//Lấy UserID và thời hạn từ Access Token đó (sử dụng hàm ParseTokenWithClaims trong util/token.go)
	claims, err := ParseTokenWithClaims(token, config.GetSecretKey())

	if err != nil {
		return 0, 0, errors.New("invalid access token")
	}

	//Get user ID from claims and convert to uint
	UserID, ok := claims["user_id"].(float64)
	userID_uint := uint(UserID)
	if !ok {
		return 0, 0, errors.New("invalid token claims: user_id is not a valid number")
	}

	//Get expire time from claims
	expFloat, ok := claims["exp"].(float64)
	if !ok {
		return 0, 0, errors.New("invalid token claims: exp is not a valid number")
	}

	//Chuyển UserID về dạng chuỗi và chuyển expFloat về time.Duration. Đồng thời kiểm tra nếu token đã hết hạn thì trả về lỗi
	expTime := time.Unix(int64(expFloat), 0)
	expiration := time.Until(expTime)

	if expiration <= 0{
		return 0, 0, errors.New("token has already expired")
	}

	return userID_uint, expiration , nil
}