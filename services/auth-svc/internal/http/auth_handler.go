package http

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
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
}

func NewAuthHandler(log logger.Logger, authService service.AuthService) *AuthHandler {
	return &AuthHandler{
		logger:      log,
		authService: authService,
	}
}

// Login godoc
// @Summary Legacy Login (disabled)
// @Description Deprecated: always returns 410. Admins use /auth/admin/login with totp_code; users use broker SSO.
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body dto.LoginRequest true "Login Credentials"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 410 {object} response.ResponseModel "Legacy login disabled"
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
		h.logger.WithContext(ctx.Request().Context()).Warn("login failed", logger.Error(err), logger.String("email", req.Email))
		return mapAuthError(ctx, err)
	}

	return response.Success(ctx, http.StatusOK, service.SuccessMessage, result)
}

// AdminLogin godoc
// @Summary Internal Admin Login with 2FA
// @Description Authenticates admins with email, password and a TOTP code (totp_code). A TOTP code works only once. Five failed attempts lock the email for 15 minutes.
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body dto.AdminLoginRequest true "Admin Credentials"
// @Success 200 {object} response.ResponseModel{data=dto.AdminLoginResponse} "Admin login success"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 401 {object} response.ResponseModel "Wrong email, password or TOTP code"
// @Failure 403 {object} response.ResponseModel "Account locked"
// @Failure 410 {object} response.ResponseModel "Password sign-in is off, use an emailed code"
// @Failure 429 {object} response.ResponseModel "Too many failed attempts, see Retry-After"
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
		h.logger.WithContext(ctx.Request().Context()).Warn("admin login failed", logger.Error(err), logger.String("email", req.Email))
		return mapAuthError(ctx, err)
	}

	return response.Success(ctx, http.StatusOK, service.SuccessMessage, result)
}

// AdminLoginMethod godoc
// @Summary How admins sign in on this server
// @Tags Auth
// @Produce json
// @Success 200 {object} response.ResponseModel{data=dto.AdminLoginMethodResponse}
// @Router /auth/admin/login/method [get]
func (h *AuthHandler) AdminLoginMethod(ctx echo.Context) error {
	return response.Success(ctx, http.StatusOK, service.SuccessMessage, dto.AdminLoginMethodResponse{Method: h.authService.AdminLoginMethod()})
}

// AdminLoginCode godoc
// @Summary Email a one-time admin sign-in code
// @Description Answers the same for every address, and only emails the admins listed in ADMIN_LOGIN_EMAILS. Keep request_id to verify the code.
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body dto.AdminLoginCodeRequest true "Admin email"
// @Success 200 {object} response.ResponseModel{data=dto.AdminLoginCodeResponse}
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 410 {object} response.ResponseModel "Email sign-in is off on this server"
// @Failure 429 {object} response.ResponseModel "Too many codes requested, see Retry-After"
// @Router /auth/admin/login/code [post]
func (h *AuthHandler) AdminLoginCode(ctx echo.Context) error {
	var req dto.AdminLoginCodeRequest
	if err := ctx.Bind(&req); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}
	if req.Email = strings.ToLower(strings.TrimSpace(req.Email)); req.Email == "" {
		return response.BadRequest(ctx, "email is required")
	}
	req.IPAddress = middleware.GetIPAddress(ctx)
	result, err := h.authService.RequestAdminLoginCode(ctx.Request().Context(), &req)
	if err != nil {
		return mapAuthError(ctx, err)
	}
	return response.Success(ctx, http.StatusOK, service.SuccessMessage, result)
}

// AdminLoginVerify godoc
// @Summary Sign in with the emailed code
// @Description A code works once, for 10 minutes, and ends after five wrong tries.
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body dto.AdminLoginVerifyRequest true "Code and the request_id it was sent for"
// @Success 200 {object} response.ResponseModel{data=dto.AdminLoginResponse} "Admin login success"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 401 {object} response.ResponseModel "Wrong code"
// @Failure 410 {object} response.ResponseModel "Code ended, request a new one"
// @Router /auth/admin/login/verify [post]
func (h *AuthHandler) AdminLoginVerify(ctx echo.Context) error {
	var req dto.AdminLoginVerifyRequest
	if err := ctx.Bind(&req); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}
	if req.RequestID == "" || req.Code == "" {
		return response.BadRequest(ctx, "request_id and code are required")
	}
	result, err := h.authService.VerifyAdminLoginCode(ctx.Request().Context(), &req)
	if err != nil {
		h.logger.WithContext(ctx.Request().Context()).Warn("admin code login failed", logger.Error(err))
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
// @Success 200 {object} response.ResponseModel{data=dto.SSOAuthorizeResponse} "Authorization URL created"
// @Failure 400 {object} response.ResponseModel "Missing field, unknown or inactive broker, or redirect_uri not allowed"
// @Failure 409 {object} response.ResponseModel "Active brokers share the callback address"
// @Failure 502 {object} response.ResponseModel "Broker SSO is unavailable"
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
// @Description Exchanges the authorization code returned by the broker. The user is identified from the verified id_token only. A first login takes over the membership the broker already reported, with its balance and history; without one it creates an unlinked F2 member.
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body dto.SSOLoginRequest true "Code, state and login ticket from the SSO redirect"
// @Success 200 {object} response.ResponseModel{data=dto.SSOLoginResponse} "SSO login success"
// @Failure 400 {object} response.ResponseModel "Missing field, or unknown or inactive broker"
// @Failure 401 {object} response.ResponseModel "SSO verification failed"
// @Failure 403 {object} response.ResponseModel "Account locked, or email missing or not verified by the broker"
// @Failure 409 {object} response.ResponseModel "Active brokers share the callback address, or the account is linked to another broker identity"
// @Failure 502 {object} response.ResponseModel "Broker SSO is unavailable"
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
// @Description Exchanges a user or admin refresh token for a new token pair. Account, membership and tenant status and the F0/F1/F2 role are re-read from the database. The old refresh token stops working; using it again more than 10 seconds later ends the whole session.
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body dto.RefreshTokenRequest true "Refresh token"
// @Success 200 {object} response.ResponseModel{data=dto.RefreshTokenResponse} "New token pair"
// @Failure 400 {object} response.ResponseModel "Bad request"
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

// Logout godoc
// @Summary Revoke Refresh Token
// @Description Invalidates a refresh token and its session, so neither can issue new tokens. An expired token also returns 200.
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body dto.LogoutRequest true "Refresh Token to Revoke"
// @Success 200 {object} response.ResponseModel "Logout success"
// @Failure 400 {object} response.ResponseModel "Bad request"
// @Failure 401 {object} response.ResponseModel "Invalid refresh token"
// @Router /auth/logout [post]
func (h *AuthHandler) Logout(ctx echo.Context) error {
	var req dto.LogoutRequest
	if err := ctx.Bind(&req); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}
	req.RefreshToken = strings.TrimSpace(req.RefreshToken)
	if req.RefreshToken == "" {
		return response.BadRequest(ctx, "refresh_token is required")
	}

	if err := h.authService.Logout(ctx.Request().Context(), &req); err != nil {
		return mapAuthError(ctx, err)
	}

	return response.Success(ctx, http.StatusOK, "logged out successfully", nil)
}

// GetProfile godoc
// @Summary Get Current Authenticated User Profile
// @Description Retrieves profile information of the authenticated user from JWT token. Admin tokens get 401; admins use /auth/admin/me.
// @Tags Auth
// @Produce json
// @Security BearerAuth
// @Success 200 {object} response.ResponseModel{data=dto.GetProfileResponse} "Profile retrieved"
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Account, membership or tenant is not active"
// @Router /auth/me [get]
func (h *AuthHandler) GetProfile(ctx echo.Context) error {
	caller, _ := middleware.GetCaller(ctx.Request().Context())
	if caller == nil {
		if c, exists := ctx.Get(middleware.LocalsCaller).(*security.CallerClaims); exists && c != nil {
			caller = c
		}
	}

	var userID uint
	if caller != nil && caller.UserID != 0 {
		userID = caller.UserID
	} else if id, ok := middleware.GetUserID(ctx.Request().Context()); ok {
		userID = id
	} else if id, exists := ctx.Get(middleware.LocalsUserID).(uint); exists {
		userID = id
	} else if id, exists := ctx.Get("userID").(uint); exists {
		userID = id
	}

	if userID == 0 {
		return response.Unauthorized(ctx, service.ErrUnauthorized.Error())
	}

	var tenantUserID *uuid.UUID
	if caller != nil && caller.TenantUserID != uuid.Nil {
		tenantUserID = &caller.TenantUserID
	}

	profile, err := h.authService.GetProfile(ctx.Request().Context(), userID, tenantUserID)
	if err != nil {
		h.logger.WithContext(ctx.Request().Context()).Warn("get profile failed", logger.Error(err), logger.UserID(strconv.FormatUint(uint64(userID), 10)))
		return mapAuthError(ctx, err)
	}

	return response.Success(ctx, http.StatusOK, service.SuccessMessage, profile)
}

func mapAuthError(ctx echo.Context, err error) error {
	var throttled *service.ThrottledError
	if errors.As(err, &throttled) {
		ctx.Response().Header().Set(echo.HeaderRetryAfter, strconv.Itoa(throttled.Seconds()))
		return response.Error(ctx, http.StatusTooManyRequests, throttled.Error(), err)
	}
	switch {
	case errors.Is(err, service.ErrInvalidCredentials),
		errors.Is(err, service.ErrLoginCodeWrong),
		errors.Is(err, service.ErrUserNotFound),
		errors.Is(err, service.ErrUnauthorized),
		errors.Is(err, service.ErrSSOFailed):
		return response.Unauthorized(ctx, err.Error())
	case errors.Is(err, service.ErrUserNotActivated),
		errors.Is(err, service.ErrAccountLocked),
		errors.Is(err, service.ErrSSOEmailRequired),
		errors.Is(err, service.ErrSSOEmailNotVerified):
		return response.Error(ctx, http.StatusForbidden, err.Error(), err)
	case errors.Is(err, service.ErrLegacyLoginDisabled),
		errors.Is(err, service.ErrPasswordLoginOff),
		errors.Is(err, service.ErrEmailLoginOff),
		errors.Is(err, service.ErrLoginCodeEnded):
		return response.Error(ctx, http.StatusGone, err.Error(), err)
	case errors.Is(err, service.ErrSSOConflict),
		errors.Is(err, service.ErrSSORedirectShared):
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
