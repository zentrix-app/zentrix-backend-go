package http

import (
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strconv"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/service"
)

type AuthHandler struct {
	logger      logger.Logger
	authService service.AuthService
	jwtManager  *security.JWTManager
}

func NewAuthHandler(log logger.Logger, authService service.AuthService) *AuthHandler {
	return &AuthHandler{
		logger:      log,
		authService: authService,
	}
}

// WithJWTManager attaches the JWTManager for JWKS / OIDC functionality.
func (h *AuthHandler) WithJWTManager(jwtManager *security.JWTManager) *AuthHandler {
	h.jwtManager = jwtManager
	return h
}

// Login godoc
// @Summary Legacy Login (User/Admin)
// @Description Deprecated login endpoint. Admins will be authenticated; normal users must use SSO.
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body dto.LoginRequest true "Login Credentials"
// @Success 200 {object} response.ResponseModel "Login success"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Router /auth/login [post]
func (h *AuthHandler) Login(ctx echo.Context) error {
	var req dto.LoginRequest
	if err := ctx.Bind(&req); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	req.Email = strings.TrimSpace(strings.ToLower(req.Email))
	if req.Email == "" || req.Password == "" {
		return response.BadRequest(ctx, "email and password are required")
	}

	req.IPAddress = middleware.GetIPAddress(ctx)
	req.UserAgent = middleware.GetUserAgent(ctx)

	result, err := h.authService.Login(ctx.Request().Context(), &req)
	if err != nil {
		h.logger.Warn("login failed", logger.Error(err), logger.String("email", req.Email))
		return mapAuthError(ctx, err)
	}

	return response.Success(ctx, http.StatusOK, service.SuccessMessage, result)
}

// AdminLogin godoc
// @Summary Internal Admin Login with 2FA
// @Description Authenticates system administrators and operators.
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body dto.AdminLoginRequest true "Admin Credentials"
// @Success 200 {object} response.ResponseModel "Admin login success"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Router /auth/admin/login [post]
func (h *AuthHandler) AdminLogin(ctx echo.Context) error {
	var req dto.AdminLoginRequest
	if err := ctx.Bind(&req); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	req.Email = strings.TrimSpace(strings.ToLower(req.Email))
	if req.Email == "" || req.Password == "" {
		return response.BadRequest(ctx, "email and password are required")
	}

	req.IPAddress = middleware.GetIPAddress(ctx)
	req.UserAgent = middleware.GetUserAgent(ctx)

	result, err := h.authService.AdminLogin(ctx.Request().Context(), &req)
	if err != nil {
		h.logger.Warn("admin login failed", logger.Error(err), logger.String("email", req.Email))
		return mapAuthError(ctx, err)
	}

	return response.Success(ctx, http.StatusOK, service.SuccessMessage, result)
}

// SSOAuthorize godoc
// @Summary Start Broker SSO / OIDC Login
// @Description Returns the broker authorization URL (Authorization Code + PKCE) and an encrypted login ticket. Redirect the browser to authorization_url and keep login_ticket until the callback.
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body dto.SSOAuthorizeRequest true "Tenant and frontend callback URL"
// @Success 200 {object} response.ResponseModel "Authorization URL created"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Router /auth/sso/authorize [post]
func (h *AuthHandler) SSOAuthorize(ctx echo.Context) error {
	var req dto.SSOAuthorizeRequest
	if err := ctx.Bind(&req); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	req.TenantCode = strings.TrimSpace(req.TenantCode)
	req.RedirectURI = strings.TrimSpace(req.RedirectURI)
	if req.TenantCode == "" || req.RedirectURI == "" {
		return response.BadRequest(ctx, "tenant_code and redirect_uri are required")
	}

	result, err := h.authService.SSOAuthorize(ctx.Request().Context(), &req)
	if err != nil {
		return mapAuthError(ctx, err)
	}

	return response.Success(ctx, http.StatusOK, service.SuccessMessage, result)
}

// SSOLogin godoc
// @Summary Complete Broker SSO / OIDC Login
// @Description Exchanges the authorization code returned by the broker. The user is identified from the verified id_token only.
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body dto.SSOLoginRequest true "Code, state and login ticket from the SSO redirect"
// @Success 200 {object} response.ResponseModel "SSO login success"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 401 {object} response.ResponseModel "SSO verification failed"
// @Router /auth/sso/callback [post]
func (h *AuthHandler) SSOLogin(ctx echo.Context) error {
	var req dto.SSOLoginRequest
	if err := ctx.Bind(&req); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}

	req.TenantCode = strings.TrimSpace(req.TenantCode)
	if req.TenantCode == "" || req.Code == "" || req.State == "" || req.LoginTicket == "" {
		return response.BadRequest(ctx, "tenant_code, code, state and login_ticket are required")
	}

	result, err := h.authService.SSOLogin(ctx.Request().Context(), &req)
	if err != nil {
		return mapAuthError(ctx, err)
	}

	return response.Success(ctx, http.StatusOK, service.SuccessMessage, result)
}

// RefreshToken godoc
// @Summary Refresh Access Token
// @Description Exchanges a user or admin refresh token for a new token pair. Account, membership and tenant status and the F0/F1/F2 role are re-read from the database.
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body dto.RefreshTokenRequest true "Refresh token"
// @Success 200 {object} response.ResponseModel "New token pair"
// @Failure 401 {object} response.ResponseModel "Invalid or expired refresh token"
// @Failure 403 {object} response.ResponseModel "Account locked"
// @Router /auth/token/refresh [post]
func (h *AuthHandler) RefreshToken(ctx echo.Context) error {
	var req dto.RefreshTokenRequest
	if err := ctx.Bind(&req); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}
	req.RefreshToken = strings.TrimSpace(req.RefreshToken)
	if req.RefreshToken == "" {
		return response.BadRequest(ctx, "refresh_token is required")
	}

	result, err := h.authService.RefreshToken(ctx.Request().Context(), &req)
	if err != nil {
		return mapAuthError(ctx, err)
	}

	return response.Success(ctx, http.StatusOK, service.SuccessMessage, result)
}

// GetProfile godoc
// @Summary Get Current Authenticated User Profile
// @Description Retrieves profile information of the authenticated user from JWT token.
// @Tags Auth
// @Produce json
// @Security BearerAuth
// @Success 200 {object} response.ResponseModel "Profile retrieved"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Router /auth/me [get]
func (h *AuthHandler) GetProfile(ctx echo.Context) error {
	userID, ok := middleware.GetUserID(ctx.Request().Context())
	if !ok {
		if id, exists := ctx.Get(middleware.LocalsUserID).(uint); exists {
			userID = id
			ok = true
		} else if id, exists := ctx.Get("userID").(uint); exists {
			userID = id
			ok = true
		}
	}
	if !ok || userID == 0 {
		return response.Unauthorized(ctx, service.ErrUnauthorized.Error())
	}

	profile, err := h.authService.GetProfile(ctx.Request().Context(), userID)
	if err != nil {
		h.logger.Warn("get profile failed", logger.Error(err), logger.UserID(strconv.FormatUint(uint64(userID), 10)))
		return mapAuthError(ctx, err)
	}

	return response.Success(ctx, http.StatusOK, service.SuccessMessage, profile)
}

// RevokeTokenRequest represents a token revocation request per RFC 7009.
type RevokeTokenRequest struct {
	Token         string `json:"token"`
	TokenTypeHint string `json:"token_type_hint,omitempty"`
}

// RevokeToken godoc
// @Summary Revoke Token
// @Description Revokes an access or refresh token per RFC 7009. Revocation is idempotent.
// @Description In this stateless RS256 architecture, acknowledgment returns HTTP 200; actual token
// @Description blacklisting is handled upstream at the API gateway / Redis layer.
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body RevokeTokenRequest true "Token Revocation Request"
// @Success 200 {object} response.ResponseModel "Token revoked"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Router /auth/token/revoke [post]
func (h *AuthHandler) RevokeToken(ctx echo.Context) error {
	var req RevokeTokenRequest
	if err := ctx.Bind(&req); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}
	req.Token = strings.TrimSpace(req.Token)
	if req.Token == "" {
		return response.BadRequest(ctx, "token is required")
	}

	// Idempotent RFC 7009 revocation acknowledgment.
	return response.Success(ctx, http.StatusOK, "token revoked", map[string]any{"status": true})
}

// LogoutRequest represents an optional logout request payload.
type LogoutRequest struct {
	Token string `json:"token,omitempty"`
}

// Logout godoc
// @Summary User / Admin Logout
// @Description Logs out the current session. Idempotent operation accepting token in body or Authorization header.
// @Description For stateless JWT sessions, client discards tokens while API gateway revokes refresh grants.
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body LogoutRequest false "Optional Logout Request"
// @Success 200 {object} response.ResponseModel "Logged out successfully"
// @Router /auth/logout [post]
func (h *AuthHandler) Logout(ctx echo.Context) error {
	var req LogoutRequest
	_ = ctx.Bind(&req)
	return response.Success(ctx, http.StatusOK, "logged out successfully", map[string]any{"status": true})
}

// JWKS godoc
// @Summary JSON Web Key Set (JWKS)
// @Description Returns the RSA public keys used by auth-svc to verify RS256 JWT tokens.
// @Tags System
// @Produce json
// @Success 200 {object} map[string]any "JWKS"
// @Failure 500 {object} response.ResponseModel "Key unconfigured"
// @Router /.well-known/jwks.json [get]
func (h *AuthHandler) JWKS(ctx echo.Context) error {
	if h.jwtManager == nil || h.jwtManager.PublicKey() == nil {
		return response.InternalError(ctx, "jwt key is not configured", errors.New("jwt key is not configured"))
	}
	pubKey := h.jwtManager.PublicKey()
	kid := h.jwtManager.KeyID()
	if kid == "" {
		kid = security.DefaultKeyID
	}
	nStr := base64.RawURLEncoding.EncodeToString(pubKey.N.Bytes())
	eStr := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pubKey.E)).Bytes())

	return ctx.JSON(http.StatusOK, map[string]any{
		"keys": []map[string]string{{
			"kty": "RSA",
			"use": "sig",
			"alg": "RS256",
			"kid": kid,
			"n":   nStr,
			"e":   eStr,
		}},
	})
}

// OpenIDConfiguration godoc
// @Summary OpenID Connect Discovery
// @Description Returns the OIDC discovery metadata configuration.
// @Tags System
// @Produce json
// @Success 200 {object} map[string]any "OIDC Configuration"
// @Router /.well-known/openid-configuration [get]
func (h *AuthHandler) OpenIDConfiguration(ctx echo.Context) error {
	scheme := "http"
	if ctx.IsTLS() || ctx.Request().Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	host := ctx.Request().Host
	if host == "" {
		host = "localhost"
	}
	baseURL := fmt.Sprintf("%s://%s", scheme, host)
	return ctx.JSON(http.StatusOK, map[string]any{
		"issuer":                                baseURL,
		"authorization_endpoint":                baseURL + "/api/v1/auth/sso/authorize",
		"token_endpoint":                        baseURL + "/api/v1/auth/sso/callback",
		"jwks_uri":                              baseURL + "/.well-known/jwks.json",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"code_challenge_methods_supported":      []string{"S256"},
		"scopes_supported":                      []string{"openid", "email", "profile"},
	})
}

func mapAuthError(ctx echo.Context, err error) error {
	switch {
	case errors.Is(err, service.ErrWrongPassword),
		errors.Is(err, service.ErrUserNotFound),
		errors.Is(err, service.ErrUnauthorized),
		errors.Is(err, service.ErrSSOFailed):
		return response.Unauthorized(ctx, err.Error())
	case errors.Is(err, service.ErrUserNotActivated),
		errors.Is(err, service.ErrAccountLocked),
		errors.Is(err, service.ErrSSOEmailRequired),
		errors.Is(err, service.ErrSSOEmailNotVerified):
		return response.Error(ctx, http.StatusForbidden, err.Error(), err)
	case errors.Is(err, service.ErrSSOConflict):
		return response.Error(ctx, http.StatusConflict, err.Error(), err)
	case errors.Is(err, service.ErrSSOProviderError):
		return response.Error(ctx, http.StatusBadGateway, err.Error(), err)
	case errors.Is(err, service.ErrDBError),
		errors.Is(err, service.ErrInternal):
		return response.InternalError(ctx, err.Error(), err)
	default:
		return response.Error(ctx, http.StatusBadRequest, err.Error(), err)
	}
}
